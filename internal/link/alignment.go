package link

import (
	"time"

	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

const (
	response     = -1
	logPage      = -2
	devicePage   = -3
	fileResponse = -4
	human        = -5
)

// The phase names the next input. Pending output is already in control.
type phase int

const (
	running phase = iota
	pages
	ack
	finishing
)

// Only the connection loop mutates exchange state. At most one packet is
// handed to the writer; a check can preempt the next page, not a fragment.
type exchange struct {
	*connection
	limits                         Timeouts
	events                         []Event
	writing                        <-chan error
	after                          func()
	control, reports               []*pb.Packet
	receipt                        *pb.Packet
	reported                       map[ID]bool
	confirming                     []ID
	again                          bool
	stage                          phase
	batch                          deviceBatch
	pairGroup                      [16]byte
	startedPause, period, checkDue time.Time
	wait                           map[int]time.Time
	expectDevices                  bool
	assembling                     time.Time
	pausedPackets, pausedBytes     int
	reportPackets, reportBytes     int
}

func (x *exchange) schedule() {
	interval := x.limits.Align
	if !x.client {
		interval = x.limits.Idle
	}
	x.period = time.Now().Add(interval)
}

func (x *exchange) now() time.Time {
	if !x.assembling.IsZero() {
		return x.assembling
	}
	return time.Now()
}

func (x *exchange) businessNow() time.Time {
	if x.stage != running {
		return x.startedPause
	}
	return x.now()
}

func (x *exchange) deadline() time.Time {
	if !x.assembling.IsZero() {
		return x.wait[human]
	}
	if x.stage != running {
		return x.checkDue
	}
	due := x.period
	if !x.client && len(x.wait) > 0 {
		due = time.Time{}
	}
	for _, t := range x.wait {
		if due.IsZero() || t.Before(due) {
			due = t
		}
	}
	return due
}

func (x *exchange) expire() error {
	if x.stage != running {
		return wire.Timeout
	}
	now := time.Now()
	for _, t := range x.wait {
		if !now.Before(t) {
			return wire.Timeout
		}
	}
	x.begin(true)
	return nil
}

// The frame reader enforces progress until the whole packet arrives. An
// alignment already pauses business waits, so never charge both pauses.
func (x *exchange) resume() {
	if x.assembling.IsZero() {
		return
	}
	d := time.Since(x.assembling)
	x.assembling = time.Time{}
	if x.stage == running {
		x.shiftWaits(d)
	} else if !x.checkDue.IsZero() {
		x.checkDue = x.checkDue.Add(d)
	}
}

func (x *exchange) shiftWaits(d time.Duration) {
	for k, t := range x.wait {
		if k != human {
			x.wait[k] = t.Add(d)
		}
	}
}

// The human deadline is absolute. The pairing handler may shorten it to
// the remaining lifetime of the local admission window.
func (x *exchange) sent(p *pb.Packet) {
	if p.GetFileRequest() != nil {
		x.wait[fileResponse] = x.now().Add(x.limits.Progress)
	}
	if !x.purpose.Grouped() && (x.client || p.GetPairResult() == nil && p.GetDevices() == nil) {
		x.pairWait(x.client && p.GetPairNonce() != nil || !x.client && p.GetPairMatched() != nil)
	}
}

func (x *exchange) pairWait(absolute bool) {
	if absolute {
		delete(x.wait, response)
		x.wait[human] = x.started.Add(x.limits.Human)
	} else {
		delete(x.wait, human)
		x.wait[response] = x.now().Add(x.limits.Progress)
	}
}

func (x *exchange) begin(request bool) {
	x.stage = pages
	x.startedPause = x.now()
	x.events = append(x.events, Event{Kind: AlignStart})
	if x.client {
		x.control = devicePages(x.manager.snapshot().rows)
	} else if request {
		x.control = []*pb.Packet{signal(pb.Signal_SIGNAL_CHECK_DEVICES)}
	}
}

func (x *exchange) finish() {
	// Internal reports have no queued event to release their budget.
	x.reportPackets, x.reportBytes = 0, 0
	x.checkDue = time.Time{}
	x.stage = running
	x.shiftWaits(time.Since(x.startedPause))
	x.schedule()
	x.events = append(x.events, Event{Kind: AlignEnd})
	x.queueReports()
	if x.again {
		x.again = false
		x.begin(true)
	}
}

func (x *exchange) writeControl() {
	p := x.control[0]
	x.control = x.control[1:]
	if len(x.control) == 0 {
		if x.stage == finishing {
			x.after = x.finish
		} else {
			stage, start := x.stage, x.startedPause
			x.after = func() {
				if x.startedPause == start && x.stage == stage && x.checkDue.IsZero() {
					x.checkDue = x.now().Add(x.limits.Progress)
				}
			}
		}
	}
	x.write(request{packet: p})
}

func (x *exchange) devices(page *pb.DevicePage) error {
	if x.stage == running {
		if x.client {
			return wire.Protocol
		}
		x.begin(false)
	}
	if x.stage != pages || x.client && len(x.control) != 0 {
		return wire.Protocol
	}
	// A spontaneous first page supersedes an unsent probe.
	x.control = nil
	if err := x.batch.add(x.manager, full, page.Records); err != nil {
		return err
	}
	if page.GetMore() {
		x.checkDue = x.now().Add(x.limits.Progress)
		return nil
	}
	x.checkDue = time.Time{}
	if err := x.manager.apply(x.ctx, x.connection, x.batch, full); err != nil {
		// Never let a blocked packet finish after authorization is lost.
		if err == wire.Membership && x.writing != nil && len(x.writing) == 0 {
			x.revoke()
		}
		return err
	}
	x.batch = deviceBatch{}
	if err := x.requireMembers(); err != nil {
		return err
	}
	x.stage = ack
	if x.client {
		x.control = []*pb.Packet{signal(pb.Signal_SIGNAL_DEVICES_OK)}
	} else {
		x.control = devicePages(x.manager.snapshot().rows)
	}
	return nil
}

func (x *exchange) receive(p *pb.Packet, size int) error {
	x.resume()
	if x.purpose.Grouped() {
		if !x.client {
			x.schedule()
		}
		if d := p.GetDevices(); d != nil {
			return x.devices(d)
		}
		if p.GetSignal() == pb.Signal_SIGNAL_DEVICES_OK {
			if x.stage != ack || len(x.control) != 0 {
				return wire.Protocol
			}
			if err := x.requireMembers(); err != nil {
				return err
			}
			x.checkDue = time.Time{}
			if x.client {
				x.finish()
			} else {
				x.stage = finishing
				x.control = []*pb.Packet{signal(pb.Signal_SIGNAL_DEVICES_OK)}
			}
			return nil
		}
		// Crossed probes and business packets can only precede the first
		// peer page, even if our reply has not reached the writer yet.
		if x.stage != running && (x.stage != pages || len(x.batch.items) != 0) {
			return wire.Protocol
		}
		if p.GetSignal() == pb.Signal_SIGNAL_CHECK_DEVICES {
			if !x.client {
				return wire.Protocol
			}
			if x.stage == running {
				x.begin(true)
			}
			return nil
		}
	}
	var key int
	var more bool
	switch {
	case p.GetLogs() != nil:
		key, more = logPage, p.GetLogs().GetMore()
	case p.GetDevices() != nil:
		key, more = devicePage, p.GetDevices().GetMore()
	case p.GetIds() != nil:
		key, more = int(p.GetIds().GetPurpose()), p.GetIds().GetMore()
	}
	if key != 0 {
		if more {
			x.wait[key] = x.businessNow().Add(x.limits.Progress)
		} else {
			delete(x.wait, key)
		}
	}
	if x.stage != running && (x.pausedPackets+x.reportPackets >= wire.MaxPausedPackets || size > wire.MaxPausedBytes-x.pausedBytes-x.reportBytes) {
		return wire.Limit
	}
	if clip := p.GetClipboard(); clip != nil {
		if x.relay == nil {
			return wire.Protocol
		}
		if x.stage != running {
			x.reportPackets++
			x.reportBytes += size
		}
		if clip.Kind >= pb.Clipboard_ENABLE {
			if x.clipboard == nil {
				return wire.Protocol
			}
			x.clipboard.Receive(clip)
			return nil
		}
		reply, err := x.relay.Receive(clip)
		if reply != nil {
			// One outstanding offer per direction. A newer offer can
			// supersede a timed-out receipt while alignment is paused.
			x.receipt = &pb.Packet{Body: &pb.Packet_Clipboard{Clipboard: reply}}
		}
		return err
	}
	if key == int(pb.IdPurpose_IDS_REMOVALS_APPLIED) {
		if x.stage != running {
			x.reportPackets++
			x.reportBytes += size
		}
		return x.confirm(p.GetIds())
	}
	if x.purpose.Grouped() && reserved(p) {
		return wire.Protocol
	}
	e := Event{Kind: Packet, Packet: p}
	if p.GetFileRequest() != nil && x.fileOwed.Swap(true) {
		return wire.Protocol
	}
	if fileReply(p) {
		_, pending := x.wait[fileResponse]
		e.Unsolicited = !pending
		delete(x.wait, fileResponse)
	}
	if !x.purpose.Grouped() {
		if result := p.GetPairResult(); result.GetStatus() == pb.PairStatus_PAIR_COMMITTED {
			x.pairGroup = [16]byte(result.GroupId)
			x.expectDevices = true
		} else if page := p.GetDevices(); page != nil {
			if !x.expectDevices {
				return wire.Protocol
			}
			for _, r := range page.Records {
				if _, _, err := parseDevice(x.pairGroup, r); err != nil {
					return err
				}
			}
			x.expectDevices = page.GetMore()
		} else {
			x.expectDevices = false
		}
		if !x.client && (p.GetPairConfirm() != "" || p.GetPairQuery() != nil) {
			// Only local work and writes remain. Each write has its own deadline.
			delete(x.wait, human)
			delete(x.wait, response)
		} else if x.client && !x.expectDevices && p.GetDevices() != nil {
			// The last page can be saved immediately. Negative results still
			// need a clean EOF to rule out trailing pages.
			delete(x.wait, response)
		} else {
			x.pairWait(x.purpose == wire.Pair && (x.client && p.GetPairMatched() != nil || !x.client && p.GetPairNonce() != nil))
		}
	}
	if x.stage != running {
		x.pausedPackets++
		x.pausedBytes += size
		e.pausedBytes = size
	}
	x.events = append(x.events, e)
	return nil
}
