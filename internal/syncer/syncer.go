// Package syncer replicates signed messages between authenticated devices.
package syncer

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

type ID = [32]byte

type EventKind int

const (
	NewMessage EventKind = iota + 1
	PayloadAdded
	Deleted
	Refresh
)

// ID identifies the item, not the deletion. Refresh has no item: reread
// history after overflow, or check ClockSkew for an invisible record.
// Events never retain message content.
type Event struct {
	Kind               EventKind
	ID                 ID
	Missing, ClockSkew bool
}

const pushLimit = 128

type feed struct {
	push         chan ID
	gap, missing chan struct{}

	mu sync.Mutex
	// A queued reply can become a push if the record changes before dispatch.
	queued map[ID]bool // true for a push, false for a payload-only reply
}

func newFeed() *feed {
	return &feed{push: make(chan ID, pushLimit), gap: make(chan struct{}, 1), missing: make(chan struct{}, 1), queued: make(map[ID]bool)}
}

func (f *feed) enqueue(id ID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.queued[id]; ok {
		f.queued[id] = true
		return
	}
	select {
	case f.push <- id:
		f.queued[id] = true
	default: // The next inventory also covers dropped pushes.
	}
}

func notify(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

type Syncer struct {
	Links            *link.Manager
	key              *record.Key
	group            [16]byte
	db               *store.Store
	files            Files
	logID            [16]byte // guarded by commit
	progress, period time.Duration
	events           chan Event
	stop             context.CancelFunc
	stopped          chan struct{}
	ready            chan struct{}
	start            sync.Once

	commit sync.Mutex // Keep event order identical to message commit order.
	mu     sync.Mutex
	feeds  map[<-chan struct{}]*feed
	closed bool
	sends  sync.WaitGroup
}

// New installs the sync handlers on a new link manager. Use one Syncer per
// group for the lifetime of the writer. Other link handlers are preserved.
// ctx is for initialization only. Call Close to stop periodic cleanup.
func New(ctx context.Context, cfg link.Config) (*Syncer, error) {
	s, err := Prepare(ctx, cfg)
	if err == nil {
		s.StartCleanup()
	}
	return s, err
}

// Prepare verifies the store and installs handlers without allowing background
// cleanup to reopen it while a replacement identity is being checkpointed.
// Call StartCleanup once published, or Close if the change is aborted.
func Prepare(ctx context.Context, cfg link.Config) (*Syncer, error) {
	return PrepareFiles(ctx, cfg, nil)
}

// PrepareFiles also attaches an optional file service to each authenticated
// sync and file session. It has the same lifetime as Prepare.
func PrepareFiles(ctx context.Context, cfg link.Config, files Files) (*Syncer, error) {
	if cfg.Store == nil || cfg.Handlers.Sync != nil || cfg.Handlers.PrepareSync != nil {
		return nil, errors.New("syncer: store and unused sync handlers required")
	}
	s := &Syncer{key: cfg.Key, group: cfg.GroupID, db: cfg.Store, files: files,
		progress: cfg.Timeouts.Progress, period: time.Minute,
		events: make(chan Event, 256), stopped: make(chan struct{}), feeds: make(map[<-chan struct{}]*feed)}
	if s.progress <= 0 {
		s.progress = wire.ProgressTimeout
	}
	cfg.Handlers.PrepareSync, cfg.Handlers.Sync = s.prepare, s.handle
	if files != nil {
		if cfg.Handlers.File != nil {
			return nil, errors.New("syncer: unused file handler required")
		}
		cfg.Handlers.File = s.handleFiles
	}
	m, err := link.New(ctx, cfg)
	if err != nil {
		return nil, err
	}
	s.Links = m
	s.ready = make(chan struct{})
	ctx, s.stop = context.WithCancel(context.Background())
	go func() {
		defer close(s.stopped)
		select {
		case <-ctx.Done():
			return
		case <-s.ready:
		}
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := s.db.Cleanup(ctx); err != nil && ctx.Err() == nil && cfg.OnError != nil {
					cfg.OnError(nil, err)
				}
			}
		}
	}()
	return s, nil
}

func (s *Syncer) StartCleanup() { s.start.Do(func() { close(s.ready) }) }

// Close waits for periodic cleanup and outstanding sends, including their
// log reads. Stop Serve and Dial first so they can release blocked sends.
func (s *Syncer) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.stop()
	<-s.stopped
	s.sends.Wait()
}

// Events is a single-consumer change feed. Use the caller's context to stop
// reading, and History to determine which items are currently visible.
func (s *Syncer) Events() <-chan Event { return s.events }

// History uses one membership snapshot for the entire page. Authors in
// Links.Members().Removed can still have visible items.
func (s *Syncer) History(ctx context.Context, after *store.Cursor, limit int) ([]store.Record, error) {
	reachable := s.Links.Members().Reachable
	return s.db.History(ctx, after, limit, func(id ID) bool { return reachable[id] })
}

// Key feeds by connection lifetime, not identity: a replacement can register
// before the previous connection's cancellation callback runs.
func (s *Syncer) prepare(ctx context.Context, _ ID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.feeds[ctx.Done()] = newFeed()
	context.AfterFunc(ctx, func() {
		s.mu.Lock()
		delete(s.feeds, ctx.Done())
		s.mu.Unlock()
	})
}

func (s *Syncer) publish(r store.Record, c store.Change, from *feed) {
	if !c.Inserted && !c.Filled {
		return
	}
	if s.files != nil && r.DeleteTarget != nil {
		s.files.Changed(*r.DeleteTarget)
	}
	missing := r.Payload == nil && !c.Deleted
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.feeds {
		if f != from {
			f.enqueue(r.ID)
		}
		if c.Gap {
			notify(f.gap)
		}
		if missing {
			notify(f.missing)
		}
	}
	e := Event{ID: r.ID, Missing: missing, ClockSkew: !record.CanAdvanceClock(time.Now().UnixMilli(), r.TimeMS)}
	switch {
	case c.Deleted:
		e.Kind = Deleted
		if r.DeleteTarget != nil {
			e.ID = *r.DeleteTarget
		}
	case r.Kind != store.Item:
		if !e.ClockSkew {
			return
		}
		e = Event{Kind: Refresh, ClockSkew: true}
	case c.Filled:
		e.Kind = PayloadAdded
	default:
		e.Kind = NewMessage
	}
	select {
	case s.events <- e:
	default:
		for {
			select {
			case dropped := <-s.events:
				e.ClockSkew = e.ClockSkew || dropped.ClockSkew
			default:
				s.events <- Event{Kind: Refresh, ClockSkew: e.ClockSkew}
				return
			}
		}
	}
}

func message(r *record.Record) store.Record {
	h, raw := r.Header(), r.Proto()
	row := store.Record{ID: r.ID(), Header: raw.Header, Payload: raw.Payload, Signature: raw.Signature,
		PayloadHash: ID(h.PayloadHash), Author: ID(h.DeviceId), TimeMS: h.GetTimeMs(), Kind: store.Kind(h.GetKind()),
		LogID: [16]byte(h.LogId), Seq: h.GetSeq()}
	if row.Kind == store.Delete && row.Payload != nil {
		target := ID(r.Payload().GetDelete().RecordId)
		row.DeleteTarget = &target
	}
	return row
}

func (s *Syncer) SendText(ctx context.Context, text string) (ID, error) {
	admissions := s.Links.Admissions()
	return s.append(ctx, nil, func(ms int64, pos record.Position) (*record.Record, error) {
		return s.key.NewScopedItem(s.group, ms, pos, &pb.Item{Text: &text}, admissions)
	})
}

// SendFile commits the staged bytes and the signed item together.
func (s *Syncer) SendFile(ctx context.Context, file *store.StagedFile, name, mediaType, caption string) (ID, error) {
	if file == nil {
		return ID{}, record.ErrInvalid
	}
	h := file.Manifest.Hash()
	admissions := s.Links.Admissions()
	item := &pb.Item{FileName: &name, MediaType: &mediaType, ManifestHash: h[:]}
	if caption != "" {
		item.Text = &caption
	}
	return s.append(ctx, file, func(ms int64, pos record.Position) (*record.Record, error) {
		return s.key.NewScopedItem(s.group, ms, pos, item, admissions)
	})
}

// Delete returns the deletion record's ID. ErrCleanupPending is a committed
// deletion; cleanup is retried automatically and the write must not be retried.
func (s *Syncer) Delete(ctx context.Context, target ID) (ID, error) {
	return s.append(ctx, nil, func(ms int64, pos record.Position) (*record.Record, error) {
		return s.key.NewDelete(s.group, ms, pos, target)
	})
}

func (s *Syncer) append(ctx context.Context, file *store.StagedFile, sign func(int64, record.Position) (*record.Record, error)) (ID, error) {
	s.commit.Lock()
	defer s.commit.Unlock()
	if !s.Links.Members().Current[s.key.ID()] {
		return ID{}, wire.Membership
	}
	var row store.Record
	if s.logID == ([16]byte{}) {
		s.logID = store.NewLogID()
	}
	build := func(seq, ms int64) (store.Record, error) {
		r, err := sign(ms, record.Position{LogID: s.logID, Seq: seq})
		if err != nil {
			return store.Record{}, err
		}
		row = message(r)
		return row, nil
	}
	var id ID
	var change store.Change
	var err error
	if file == nil {
		id, change, err = s.db.AppendMessage(ctx, s.logID, build)
	} else {
		id, change, err = s.db.AppendFile(ctx, s.logID, build, file)
	}
	if change.Inserted && row.Seq >= 100_000 {
		s.logID = [16]byte{}
	}
	s.publish(row, change, nil)
	if s.files != nil && change.Inserted && file != nil {
		s.files.Changed(row.ID)
	}
	return id, err
}

func (p *peer) receive(raw *pb.Record) (store.Record, error) {
	r, err := record.FromProto(raw, p.owner.group)
	if errors.Is(err, record.ErrLimit) {
		return store.Record{}, wire.Limit
	}
	if err != nil || r.Header().GetKind() < pb.Kind_KIND_ITEM {
		return store.Record{}, wire.Record
	}
	key := p.owner.Links.AuthorKey(ID(r.Header().DeviceId))
	if key == nil {
		p.realign()
		return store.Record{}, nil
	}
	if r.Verify(key) != nil {
		return store.Record{}, wire.Record
	}
	row := message(r)
	if row.Kind == store.Item && row.Payload != nil && !p.owner.visibleTo(p.owner.key.ID(), row) {
		return store.Record{}, wire.Membership
	}
	p.owner.commit.Lock()
	defer p.owner.commit.Unlock()
	change, err := p.owner.db.SaveMessage(p.ctx, row)
	if errors.Is(err, store.ErrInvalidRecord) {
		return store.Record{}, wire.Record
	}
	if err != nil && !errors.Is(err, store.ErrCleanupPending) {
		return store.Record{}, err
	}
	p.owner.publish(row, change, p.feed)
	if p.owner.files != nil && (change.Inserted || change.Filled) && row.Kind == store.Item &&
		r.Payload().GetItem().GetManifestHash() != nil {
		p.owner.files.Changed(row.ID)
	}
	return row, nil
}
