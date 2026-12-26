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
	Discovery
	Failure
)

type Event struct {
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
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-r.links.Changes():
			n.emit(Event{Kind: DevicesChanged})
		case e := <-r.syncer.Events():
			n.emit(Event{Kind: MessageChanged, Message: e})
		}
	}
}

func (n *Node) report(address string, err error) {
	n.emit(Event{Kind: Failure, Address: address, Err: err})
}

func (n *Node) emit(e Event) {
	select {
	case n.events <- e:
	default:
		select {
		case <-n.events:
		default:
		}
		select {
		case n.events <- Event{Kind: Refresh}:
		default:
		}
	}
}
