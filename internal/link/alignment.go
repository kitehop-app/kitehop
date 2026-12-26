package link

import (
	"time"

	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	response     = -1
	logPage      = -2
	devicePage   = -3
	fileResponse = -4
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
	reported                       map[ID]bool
	confirming                     []ID
	again                          bool
	stage                          phase
	batch                          deviceBatch
	pairGroup                      [16]byte
	startedPause, period, checkDue time.Time
	wait                           map[int]time.Time
	inFlight, expectDevices        bool
}

func (x *exchange) schedule() {
	interval := x.limits.Align
	if !x.client {
		interval = x.limits.Idle
	}
	x.period = time.Now().Add(interval)
}

func (x *exchange) businessNow() time.Time {
	if x.stage != running {
		return x.startedPause
	}
	return time.Now()
}

func (x *exchange) deadline() time.Time {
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

// A prefix is only a progress hint. Do not decode or apply an incomplete
// page. ID lists share a packet type but have independent deadlines.
func fragmentKey(b []byte) int {
	ids := false
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return 0
		}
		b = b[n:]
		if ids && num == 1 && typ == protowire.VarintType {
			v, n := protowire.ConsumeVarint(b)
			if n > 0 && v >= 1 && v <= uint64(pb.IdPurpose_IDS_FILES) {
				return int(v)
			}
			return 0
		}
		if !ids && typ == protowire.BytesType {
			switch num {
			case 4:
				return devicePage
			case 12:
				return logPage
			case 13:
				size, n := protowire.ConsumeVarint(b)
				if n < 0 || size > wire.MaxPacket {
					return 0
				}
				b, ids = b[n:min(len(b), n+int(size))], true
				continue
			case 16, 17:
				return fileResponse
			}
		}
		n = protowire.ConsumeFieldValue(num, typ, b)
		if n < 0 {
			return 0
		}
		b = b[n:]
	}
	return 0
}

func (x *exchange) fragment(key int) {
	if !x.client && x.purpose.Grouped() {
		x.schedule()
	}
	until := time.Now().Add(x.limits.Progress)
	if x.stage != running {
		// One packet may already have been in flight when we paused.
		if x.stage == pages && !x.checkDue.IsZero() && (x.inFlight || key == devicePage) {
			x.checkDue = until
		}
		return
	}
	if _, ok := x.wait[key]; ok {
		x.wait[key] = until
	}
	if key == devicePage && x.expectDevices {
		x.wait[response] = until
	}
}

// The human deadline is absolute. The pairing handler may shorten it to
// the remaining lifetime of the local admission window.
func (x *exchange) sent(p *pb.Packet) {
	if p.GetFileRequest() != nil {
		x.wait[fileResponse] = time.Now().Add(x.limits.Progress)
	}
	if x.purpose.Grouped() {
		return
	}
	if x.client && p.GetPairNonce() != nil || !x.client && p.GetPairMatched() != nil {
		x.wait[response] = x.started.Add(x.limits.Human)
	} else {
		x.wait[response] = time.Now().Add(x.limits.Progress)
	}
}

func (x *exchange) begin(request bool) {
	x.stage = pages
	x.startedPause = time.Now()
	x.events = append(x.events, Event{Kind: AlignStart})
	x.inFlight = true
	if x.client {
		x.control = devicePages(x.manager.snapshot().rows)
	} else if request {
		x.control = []*pb.Packet{signal(pb.Signal_SIGNAL_CHECK_DEVICES)}
	}
}

func (x *exchange) finish() {
	x.checkDue = time.Time{}
	x.stage = running
	d := time.Since(x.startedPause)
	for k, t := range x.wait {
		x.wait[k] = t.Add(d)
	}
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
					x.checkDue = time.Now().Add(x.limits.Progress)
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
	x.inFlight = false
	if page.GetMore() {
		x.checkDue = time.Now().Add(x.limits.Progress)
		return nil
	}
	x.checkDue = time.Time{}
	if err := x.manager.apply(x.ctx, x.connection, x.batch, full); err != nil {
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

func (x *exchange) receive(p *pb.Packet) error {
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
		x.inFlight = false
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
	if key == int(pb.IdPurpose_IDS_REMOVALS_APPLIED) {
		ids := p.GetIds().RecordIds
		left := wire.MaxDeviceRecords - len(x.confirming)
		if len(ids) > left || more && len(ids) == left {
			return wire.Limit
		}
		for _, id := range ids {
			x.confirming = append(x.confirming, ID(id))
		}
		if more {
			return nil
		}
		err := x.confirm(x.confirming)
		x.confirming = nil
		return err
	}
	if x.purpose.Grouped() && reserved(p) {
		return wire.Protocol
	}
	switch p.GetBody().(type) {
	case *pb.Packet_FileManifest, *pb.Packet_FileBlock:
		delete(x.wait, fileResponse)
	case *pb.Packet_Signal:
		if p.GetSignal() == pb.Signal_SIGNAL_UNAVAILABLE {
			delete(x.wait, fileResponse)
		}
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
		switch {
		case x.client && !x.expectDevices && p.GetDevices() != nil:
			// The last page can be saved immediately. Negative results still
			// need a clean EOF to rule out trailing pages.
			delete(x.wait, response)
		case x.purpose == wire.Pair && (x.client && p.GetPairMatched() != nil || !x.client && p.GetPairNonce() != nil):
			x.wait[response] = x.started.Add(x.limits.Human)
		default:
			x.wait[response] = time.Now().Add(x.limits.Progress)
		}
	}
	x.events = append(x.events, Event{Kind: Packet, Packet: p})
	return nil
}
