package node

import (
	"github.com/kitehop-app/kitehop/internal/discovery"
	"github.com/kitehop-app/kitehop/internal/syncer"
)

type EventKind int

const (
	Refresh EventKind = iota + 1 // state changed or events overflowed; reread snapshots
	DevicesChanged
	MessageChanged
	FilesChanged
	Discovery
	Failure
	RelayChanged
)

type Event struct {
	Retired   <-chan struct{} // ignore queued changes from a stopped writer
	Kind      EventKind
	Message   syncer.Event
	Discovery discovery.Event
	Address   string
	Err       error
}

// Events is a single-consumer feed. Pairing prompts go directly to the UI,
// never through this bounded queue. Shutdown closes the channel.
func (n *Node) Events() <-chan Event { return n.events }

func (n *Node) forward(r *runtime) {
	files, unsubscribe := r.files.Subscribe()
	defer unsubscribe()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-r.relay.Changes():
			n.emit(Event{Kind: RelayChanged, Retired: r.ctx.Done()})
		case <-files:
			n.emit(Event{Kind: FilesChanged, Retired: r.ctx.Done()})
		case <-r.links.Changes():
			r.files.Changed(ID{})
			n.emit(Event{Kind: DevicesChanged})
		case e := <-r.syncer.Events():
			n.emit(Event{Kind: MessageChanged, Message: e, Retired: r.ctx.Done()})
		}
	}
}

func (n *Node) report(address string, err error) {
	if n.ctx.Err() == nil {
		n.emit(Event{Kind: Failure, Address: address, Err: err})
	}
}

func (n *Node) emit(e Event) {
	// Serialize producers so the refresh cannot lose its slot to another send.
	n.eventMu.Lock()
	defer n.eventMu.Unlock()
	select {
	case n.events <- e:
		return
	default:
	}
	n.replaceWithRefresh(e.Message.ClockSkew)
}

// After the last writer drains, discard its queued IDs and discovery
// notices. A single refresh re-reads the offline device and file snapshots.
func (n *Node) refreshLocal() {
	n.eventMu.Lock()
	defer n.eventMu.Unlock()
	n.replaceWithRefresh(false)
}

func (n *Node) replaceWithRefresh(skew bool) {
	for {
		select {
		case dropped := <-n.events:
			skew = skew || dropped.Message.ClockSkew
		default:
			n.events <- Event{Kind: Refresh, Message: syncer.Event{ClockSkew: skew}}
			return
		}
	}
}
