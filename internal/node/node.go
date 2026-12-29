// Package node runs one local device. Its listener and event stream survive
// enrollment and changes of identity.
package node

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"slices"
	"sync"

	"github.com/kitehop-app/kitehop/internal/discovery"
	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/members"
	"github.com/kitehop-app/kitehop/internal/pair"
	"github.com/kitehop-app/kitehop/internal/relay"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/syncer"
	"github.com/kitehop-app/kitehop/internal/transfer"
	"github.com/kitehop-app/kitehop/internal/wire"
)

type Config struct {
	Chats       link.ChatHandler
	Clipboard   *relay.Exchange  // optional, shared by this installation's active chats
	Downloads   *transfer.Budget // optional installation-wide automatic download quota
	Dir         string
	Keys        keystore.Store // nil uses the system store; pass a fallback only after warning the user
	Listen      string         // default :45873
	Interface   string         // optional discovery interface
	NoDiscovery bool
	LocalOnly   bool // keep an existing history readable without starting networking
	Manual      []string
	PairUI      pair.OldUI // required only to open an admission window
}

var errLocalOnly = errors.New("node: local history")

type Node struct {
	ctx        context.Context
	cancel     context.CancelFunc
	network    context.Context // canceled before draining a chat into local history
	disconnect context.CancelFunc
	offline    chan struct{} // closed once the listener has stopped
	done       chan struct{}
	err        error
	l          net.Listener
	h          *home.Home
	slot       *home.Slot
	ui         pair.OldUI
	browse     *discovery.Config
	eventMu    sync.Mutex
	events     chan Event

	chats      link.ChatHandler
	clipboard  *relay.Exchange
	downloads  *transfer.Account
	changing   sync.Mutex // only one outgoing enrollment or identity change at a time
	mu         sync.RWMutex
	run        *runtime
	generation context.Context
	retire     context.CancelFunc
	readers    sync.WaitGroup // immutable archives can outlive one runtime, not the node
	token      string
	manual     []string
	saved      []string
}

// All tasks using a particular key and group stop together.
type runtime struct {
	localOnly  bool
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup // every writer and network task
	readers    sync.WaitGroup // local reads and accounting survive network shutdown
	stopBudget context.CancelFunc
	links      *link.Manager
	server     *pair.Server
	syncer     *syncer.Syncer
	files      *transfer.Manager
	relay      *relay.Hub
	updates    chan []string
	home       *home.Home
}

// Start holds the data directory until Stop or cancellation of ctx.
func Start(ctx context.Context, cfg Config) (*Node, error) {
	var manual, saved []string
	var err error
	if !cfg.LocalOnly {
		manual, err = link.ManualAddresses(cfg.Manual)
		if err != nil {
			return nil, err
		}
	}
	if cfg.Keys == nil {
		cfg.Keys, err = keystore.Open()
		if err != nil {
			return nil, err
		}
		if cfg.Keys.IsFallback() {
			return nil, errors.New("node: confirm unencrypted file key storage before use")
		}
	}
	open := home.OpenSlot
	if cfg.LocalOnly {
		open = home.OpenExistingSlot
	}
	slot, h, err := open(ctx, cfg.Dir, cfg.Keys)
	if err != nil {
		return nil, err
	}
	var l net.Listener
	if !cfg.LocalOnly {
		saved, err = h.Addresses(ctx)
		if err == nil {
			manual, err = link.ManualAddresses(append(manual, saved...))
		}
		if cfg.Listen == "" {
			cfg.Listen = ":45873"
		}
		if err == nil {
			l, err = new(net.ListenConfig).Listen(ctx, "tcp", cfg.Listen)
		}
		if err != nil {
			h.Close()
			slot.Close()
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	n := &Node{chats: cfg.Chats, clipboard: cfg.Clipboard, ctx: ctx, cancel: cancel, done: make(chan struct{}), l: l, h: h, ui: cfg.PairUI,
		slot: slot, token: rand.Text(),
		manual: manual, saved: saved, events: make(chan Event, 256)}
	network, disconnect := context.WithCancelCause(ctx)
	n.network, n.disconnect = network, func() { disconnect(errLocalOnly) }
	n.offline = make(chan struct{})
	if cfg.LocalOnly {
		n.disconnect()
	}
	n.downloads = cfg.Downloads.Account()
	n.generation, n.retire = context.WithCancel(ctx)
	if !cfg.NoDiscovery && l != nil {
		n.browse = &discovery.Config{Port: uint16(l.Addr().(*net.TCPAddr).Port), Interface: cfg.Interface}
	}
	if err := n.rebuild(""); err != nil {
		cancel()
		if l != nil {
			l.Close()
		}
		h.Close()
		slot.Close()
		return nil, err
	}
	go n.serve()
	return n, nil
}

func (n *Node) Addr() string {
	if n.l == nil || context.Cause(n.network) == errLocalOnly {
		return ""
	}
	return n.l.Addr().String()
}

// MakeLocalOnly is irreversible for this node. Cancel networking first,
// including any in-flight enrollment, then drain the old runtime. Like Stop,
// call it outside callbacks. The local API and its event stream stay open.
func (n *Node) MakeLocalOnly() error {
	n.disconnect()
	<-n.offline
	n.changing.Lock()
	defer n.changing.Unlock()
	if n.ctx.Err() != nil {
		return net.ErrClosed
	}
	// Barrier with pin: a writer that saw a live network has registered
	// with wg before we wait. No reader, account or database is replaced.
	n.mu.Lock()
	r := n.run
	n.mu.Unlock()
	if r == nil {
		return net.ErrClosed
	}
	r.stopNetwork()
	if r.stopBudget != nil {
		r.files.Changed(ID{}) // account for any final partial download
	}
	n.refreshLocal()
	return nil
}

// CredentialNames returns only slot-relative references. If enumeration
// fails, the caller must keep the slot intact and retry later.
func (n *Node) CredentialNames() []string { return n.slot.CredentialNames() }

// ReleaseDownloads must follow shutdown and successful deletion of local data.
func (n *Node) ReleaseDownloads() {
	select {
	case <-n.done:
		n.downloads.Release()
	default:
	}
}

// Stop waits for all callbacks, connections and database users. Call it
// outside pairing callbacks; those must return on context cancellation.
func (n *Node) Stop() error {
	n.cancel()
	<-n.done
	return n.err
}

func (n *Node) accept() {
	stop := context.AfterFunc(n.network, func() { n.l.Close() })
	defer stop()
	for {
		raw, err := n.l.Accept()
		if err != nil {
			if n.network.Err() == nil {
				n.err = err
				n.report(n.Addr(), err)
				n.cancel()
			}
			break
		}
		n.mu.RLock()
		if r := n.run; r != nil && n.network.Err() == nil {
			r.links.Accept(r.ctx, raw, &r.wg)
		} else {
			raw.Close()
		}
		n.mu.RUnlock()
	}
	n.l.Close()
}

func (n *Node) serve() {
	if n.l != nil {
		n.accept()
	}
	close(n.offline)
	<-n.ctx.Done()
	n.changing.Lock()
	defer n.changing.Unlock()
	n.mu.Lock()
	r := n.run
	n.run = nil
	n.mu.Unlock()
	if r != nil {
		r.stop()
	}
	n.readers.Wait()
	n.err = errors.Join(n.err, n.h.Close(), n.slot.Close())
	close(n.events)
	close(n.done)
}

func (r *runtime) stop() {
	r.stopNetwork()
	if r.stopBudget != nil {
		r.stopBudget()
	}
	r.readers.Wait()
	if r.files != nil {
		r.files.DetachBudget()
	}
}

// The changing lock serializes retirement and final shutdown. A stopped
// syncer retains its verified membership snapshot for local readers.
func (r *runtime) stopNetwork() {
	if r.localOnly {
		return
	}
	r.cancel()
	if r.relay != nil {
		r.relay.Close()
	}
	r.wg.Wait()
	if r.syncer != nil {
		r.syncer.Close()
	}
	r.localOnly = true
}

// Callers serialize identity changes with changing. Never wait on callbacks
// while holding mu. No incoming work can attach to a detached runtime.
func (n *Node) rebuild(adder string) error {
	n.mu.Lock()
	old := n.run
	n.run = nil
	n.mu.Unlock()
	if old != nil {
		old.stop()
	}
	r, err := n.prepare(n.ctx, n.h)
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.startLocked(r, adder)
	return nil
}

// Prepare validates the durable state without accepting or dialing peers.
func (n *Node) prepare(ctx context.Context, h *home.Home) (*runtime, error) {
	cfg := h.Config()
	if cfg.Key == nil {
		return nil, home.ErrKey
	}
	cfg.OnError = func(addr net.Addr, err error) {
		if addr == nil {
			n.report("", err)
		} else {
			n.report(addr.String(), err)
		}
	}
	r := &runtime{home: h, localOnly: n.network.Err() != nil}
	var err error
	if cfg.Store != nil {
		r.files = transfer.New(cfg.Store, cfg.Key.ID(), func() members.Result { return r.links.Members() }, func(ctx context.Context) (uint64, error) {
			var total uint64
			err := n.slot.Archives(ctx, h, func(_ home.Group, a *store.Archive) error {
				size, err := a.FileUsage(ctx)
				total += size
				return err
			})
			return total, err
		})
	}
	if r.localOnly || cfg.Store == nil {
		r.links, err = link.New(ctx, cfg)
	} else {
		r.server = pair.NewServer(h, n.ui)
		cfg.Handlers.Result = r.server.Result
		if n.ui != nil {
			cfg.Handlers.Pair = r.server.Pair
		}
		r.relay = relay.New()
		cfg.Relay = r.relay
		cfg.Clipboard = n.clipboard
		cfg.Chats = n.chats
		r.syncer, err = syncer.PrepareFiles(ctx, cfg, r.files)
		if err != nil {
			r.relay.Close()
		}
	}
	if err != nil {
		return nil, err
	}
	r.ctx, r.cancel = context.WithCancel(n.network)
	if r.syncer != nil {
		r.links = r.syncer.Links
	}
	return r, nil
}

func (n *Node) startLocked(r *runtime, adder string) {
	var candidates chan discovery.Event
	if r.files != nil && n.downloads != nil {
		r.files.AttachBudget(n.downloads)
		ctx, stop := context.WithCancel(n.ctx)
		r.stopBudget = stop
		r.readers.Go(func() { r.files.WatchBudget(ctx) })
	}
	if r.syncer != nil {
		r.syncer.StartCleanup()
		if adder != "" && len(n.manual) < wire.MaxCandidates && !slices.Contains(n.manual, adder) {
			n.manual = append(n.manual, adder)
		}
		candidates = make(chan discovery.Event, 32)
		r.updates = make(chan []string, 1)
		d := link.Dialer{Manager: r.links, Manual: n.manual, ManualUpdates: r.updates, OnError: n.report}
		r.wg.Go(func() {
			if err := d.Run(r.ctx, candidates); err != nil && r.ctx.Err() == nil {
				n.report("", err)
			}
		})
		r.wg.Go(func() { n.forward(r) })
	}
	if n.browse != nil && n.network.Err() == nil {
		r.wg.Go(func() {
			err := n.browse.Run(r.ctx, func(e discovery.Event) {
				if candidates != nil {
					select {
					case candidates <- e:
					case <-r.ctx.Done():
						return
					}
				}
				e.Addresses = slices.Clone(e.Addresses)
				n.emit(Event{Kind: Discovery, Discovery: e})
			})
			if err != nil && r.ctx.Err() == nil {
				n.report("", err)
			}
		})
	}
	n.run = r
}

// SetManual replaces the in-memory dial targets, including any address learned
// on joining. Removing a target stops retries, not an established session.
func (n *Node) SetManual(addresses []string) error {
	manual, err := link.ManualAddresses(addresses)
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.run == nil || n.network.Err() != nil {
		return net.ErrClosed
	}
	n.setManual(manual)
	return nil
}

func (n *Node) SavedAddresses() []string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.network.Err() != nil {
		return nil
	}
	return slices.Clone(n.saved)
}

// Connect persists only explicit targets. Keep any transient address learned
// while joining, but don't write discovered addresses to disk.
func (n *Node) Connect(ctx context.Context, address string) error {
	addr, err := link.Address(address)
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.run == nil || n.network.Err() != nil || n.stale(ctx) {
		return net.ErrClosed
	}
	manual := n.manual
	if !slices.Contains(manual, addr) {
		if len(manual) >= wire.MaxCandidates {
			return wire.Limit
		}
		manual = append(slices.Clone(manual), addr)
	}
	if !slices.Contains(n.saved, addr) {
		if len(n.saved) >= wire.MaxCandidates {
			return wire.Limit
		}
		saved := append(n.saved, addr)
		if err := n.h.SaveAddresses(ctx, saved); err != nil {
			return err
		}
		n.saved = saved
	}
	n.setManual(manual)
	return nil
}

func (n *Node) setManual(manual []string) {
	n.manual = manual
	if updates := n.run.updates; updates != nil {
		select {
		case <-updates:
		default:
		}
		updates <- manual
	}
}
