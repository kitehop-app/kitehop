package api

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/transfer"
)

type Message struct {
	ID            string `json:"id"`
	TimeMS        int64  `json:"time_ms"`
	Author        string `json:"author"`
	AuthorRemoved bool   `json:"author_removed"`
	Text          string `json:"text"`
	File          string `json:"file,omitempty"`
}

func (s *Server) send(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !read(w, r, &in) {
		return
	}
	if len(in.Text) == 0 || len(in.Text) > record.MaxTextSize {
		fail(w, "text")
		return
	}
	v, err := s.n.SendText(r.Context(), in.Text)
	if err != nil {
		fail(w, problem(err))
		return
	}
	write(w, Result{ID: id(v)})
}

func (s *Server) history(ctx context.Context, visit func(node.Message) error) error {
	const pageSize = 16
	var after *store.Cursor
	for {
		rows, err := s.n.History(ctx, after, pageSize)
		if err != nil {
			return err
		}
		for _, m := range rows {
			if err := visit(m); err != nil {
				return err
			}
		}
		if len(rows) < pageSize {
			return nil
		}
		after = &rows[len(rows)-1].Cursor
	}
}

func (s *Server) delete(w http.ResponseWriter, r *http.Request) {
	prefix := strings.ToLower(r.PathValue("id"))
	if len(prefix) < 8 || len(prefix) > 64 || strings.Trim(prefix, "0123456789abcdef") != "" {
		fail(w, "input")
		return
	}
	var target node.ID
	matches := 0
	err := s.history(r.Context(), func(m node.Message) error {
		if strings.HasPrefix(id(m.ID), prefix) {
			target = m.ID
			matches++
		}
		return nil
	})
	if err != nil {
		fail(w, problem(err))
		return
	}
	if matches == 0 {
		fail(w, "not_found")
		return
	}
	if matches > 1 {
		fail(w, "ambiguous")
		return
	}
	v, err := s.n.Delete(r.Context(), target)
	pending := errors.Is(err, store.ErrCleanupPending)
	if err != nil && !pending {
		fail(w, problem(err))
		return
	}
	write(w, Result{ID: id(v), Cleanup: pending})
}

func messageEvent(m node.Message) Event {
	var name string
	if m.Item.GetFileName() != "" {
		name = transfer.Name(m.Item.GetFileName())
	}
	return Event{Type: "message", Message: &Message{ID: id(m.ID), TimeMS: m.TimeMS, Author: id(m.Author),
		AuthorRemoved: m.AuthorRemoved, Text: m.Item.GetText(), File: name}}
}

func (s *Server) archives(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		fail(w, "input")
		return
	}
	changed := s.n.Changed(r.Context())
	defer s.watchArchive(w, r.Context(), changed)()
	send := s.readStream(w, r.Context())
	err := s.n.ArchivedHistory(r.Context(), func(m node.Message) error {
		return send(messageEvent(m))
	})

	// Payloads are pinned to the old identity. The final frame carries
	// no payload and must not be dropped when that identity retires.
	end := Event{Type: "done"}
	select {
	case <-changed:
		err = net.ErrClosed
	default:
	}
	if errors.Is(err, net.ErrClosed) {
		end = Event{Type: "error", Error: "expired"}
	} else if err != nil {
		end = Event{Type: "error", Error: problem(err)}
	}
	streaming(w)(end)
}

// A stopped reader can block even the last Flush. Give a healthy response
// time to finish on retirement, but always interrupt shutdown immediately.
func (s *Server) watchArchive(w http.ResponseWriter, ctx context.Context, changed <-chan struct{}) func() {
	done, stopped := make(chan struct{}), make(chan struct{})
	c := http.NewResponseController(w)
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			case <-s.done:
			case <-ctx.Done():
			case <-changed:
				_ = c.SetWriteDeadline(time.Now().Add(time.Second))
				changed = nil
				continue
			}
			_ = c.SetWriteDeadline(time.Now())
			return
		}
	}()
	return func() {
		close(done)
		<-stopped
	}
}

func (s *Server) messages(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.n.Group(); !ok {
		fail(w, problem(home.ErrState))
		return
	}
	q := r.URL.Query()
	limit := -1
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 0 {
			fail(w, "input")
			return
		}
		limit = n
	}
	follow, text := q.Get("follow") == "true", q.Get("text") == "true"
	emit := s.readStream(w, r.Context())
	ctx := r.Context()
	// Subscribe before taking the snapshot. Deduplicate overlap by ID, not
	// timestamp: an offline device can supply items from yesterday.
	var ch <-chan Event
	var seen map[node.ID]bool
	if follow {
		var unsubscribe func()
		ch, unsubscribe = s.events.subscribe()
		defer unsubscribe()
		seen = make(map[node.ID]bool)
	}
	show := func(m node.Message) error {
		return emit(messageEvent(m))
	}
	byID := func(v node.ID) error {
		m, err := s.n.Message(ctx, v)
		if err != nil || m == nil {
			return err
		}
		return show(*m)
	}
	// Retain at most the requested tail of IDs, not a buffer of large texts.
	var tail []node.ID
	next := 0
	visit := func(m node.Message) error {
		if seen[m.ID] || text && m.Item.Text == nil {
			return nil
		}
		if follow {
			seen[m.ID] = true
		}
		switch {
		case limit < 0:
			return show(m)
		case limit == 0:
		case len(tail) < limit:
			tail = append(tail, m.ID)
		default:
			tail[next] = m.ID
			next = (next + 1) % limit
		}
		return nil
	}
	err := s.history(ctx, visit)
	for i := 0; err == nil && i < len(tail); i++ {
		err = byID(tail[(next+i)%len(tail)])
	}
	tail = nil
	limit = -1
	if err == nil && !follow {
		emit(Event{Type: "done"})
		return
	}
	if err == nil {
		err = emit(Event{Type: "ready"})
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	warned := false
	for err == nil {
		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		case <-s.n.Changed(ctx):
			return
		case <-tick.C:
			offline := s.events.offline()
			if offline && !warned {
				err = emit(Event{Type: "network"})
			}
			warned = offline
		case e := <-ch:
			switch e.Type {
			case "refresh":
				err = s.history(ctx, visit)
			case "message":
				b, _ := hex.DecodeString(e.ID)
				v := node.ID(b)
				if !seen[v] {
					var m *node.Message
					m, err = s.n.Message(ctx, v)
					if err == nil && m != nil {
						err = visit(*m)
					}
				}
			}
		}
	}
	emit(Event{Type: "error", Error: problem(err)})
}
