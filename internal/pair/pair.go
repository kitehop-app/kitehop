// Package pair enrolls a device over a single authenticated connection.
package pair

import (
	"context"
	"errors"
	"io"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

type Status int

const (
	DoNotConfirm Status = iota + 1 // Warn not to confirm on the new device.
	Added                          // Advise removing the member if the new device resets.
	Interrupted                    // Discard the digits. Only a manual retry may start again.
	Waiting                        // Query manually or abandon and reset.
	Joined
	NotCommitted
	Invalid
)

type Outcome struct {
	Status  Status
	Name    string // Adder on Joined, new member on Added.
	Members int
	// Restore survives a result query. Only the inviter gets both IDs,
	// after commit. The peer cannot nominate an old identity or chat.
	Restore          bool
	Inviter, AddedID link.ID
}

// Input must bind its field to this invocation, clearing and invalidating it
// on return or cancellation. Matched must return an error unless the user
// was shown the match. Result reports the outcome and any required warning.
type OldUI interface {
	Input(context.Context) (string, error)
	Matched(context.Context) error
	Result(Outcome)
}

// ShowCode displays the digits with confirmation disabled. Only Confirm may
// enable it: ask whether the old device shows a match, with no default focus.
// Confirm must return on cancellation. Result clears any displayed digits.
type NewUI interface {
	ShowCode(string)
	Confirm(context.Context) (bool, error)
	Result(Outcome)
}

func receive(ctx context.Context, s *link.Session) (*pb.Packet, error) {
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case e, open := <-s.Events:
		if !open {
			return nil, io.ErrUnexpectedEOF
		}
		return e.Packet, nil
	}
}

// No peer packet is legal during a prompt. Cancel and join the prompt on
// every exit so stale user input cannot reach another attempt.
func prompt[T any](ctx context.Context, s *link.Session, ask func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithCancel(ctx)
	var answer, zero T
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		answer, err = ask(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case <-s.Events:
		return zero, wire.Protocol
	case <-ctx.Done():
	case <-done:
	}
	if cause := context.Cause(ctx); cause != nil {
		return zero, cause
	}
	if err != nil {
		return zero, wire.PairFailed
	}
	return answer, nil
}

func nonce(value [32]byte) *pb.Packet {
	return &pb.Packet{Body: &pb.Packet_PairNonce{PairNonce: value[:]}}
}

// Do not pass credential, persistence or UI diagnostics to the peer.
func failure(err error) error {
	var code wire.Code
	if errors.As(err, &code) {
		return code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return wire.Timeout
	}
	return wire.PairFailed
}
