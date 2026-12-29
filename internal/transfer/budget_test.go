package transfer

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/store"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// Model successful writes in the scheduler's local snapshot. An account
// must never read or call into another conversation's storage.
type quotaDisk struct{ *disk }

func (d quotaDisk) SaveFileBlock(_ context.Context, id ID, _ uint32, data []byte) error {
	for i := range d.rows {
		f := &d.rows[i]
		if f.ID == id {
			f.Saved += uint64(len(data))
			f.Next++
			f.Complete = f.Saved == f.Size
			return nil
		}
	}
	return store.ErrFileUnavailable
}

func (d quotaDisk) ClearFile(_ context.Context, id ID) error {
	for i := range d.rows {
		f := &d.rows[i]
		if f.ID == id {
			f.Cleared, f.Complete, f.Saved = true, false, 0
			return nil
		}
	}
	return store.ErrFileUnavailable
}

func quotaFile(size, saved uint64) store.FileState {
	return store.FileState{ID: first, Author: a, Size: size, Saved: saved, HasManifest: true, Complete: size == saved}
}

func withBudget(account *Account, archive uint64, rows ...store.FileState) (*Manager, *disk) {
	m, d := manager(archive, rows...)
	m.db = quotaDisk{d}
	m.AttachBudget(account)
	return m, d
}

func usage(t *testing.T, m *Manager, want uint64) {
	t.Helper()
	_, got, err := m.Files(t.Context())
	if err != nil || got != want {
		t.Fatalf("usage: want %d, got %d (%v)", want, got, err)
	}
}

func TestBudgetWaitsForAllHistoriesAndAllowsManual(t *testing.T) {
	budget := NewBudget()
	one, _ := withBudget(budget.Account(), 0, quotaFile(30, 0))
	next(t, one, a, false) // even before the other conversations have opened
	local := store.FileState{ID: second, Author: self, Size: 400, Saved: 400, Complete: true, Local: true}
	two, disk := withBudget(budget.Account(), Limit-90, quotaFile(80, 70), local)
	budget.Ready()
	next(t, one, a, false) // registered but not yet measured
	usage(t, two, Limit-20)
	disk.beforeList = func() { t.Fatal("other chat queried my disk") }
	next(t, one, a, false)
	state(t, one, 0, "limit", Limit-20)
	if err := one.Fetch(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	req := next(t, one, a, true)
	if err := one.Reply(t.Context(), a, req, &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: make([]byte, 30)}}); err != nil {
		t.Fatal(err)
	}
	usage(t, one, Limit+10)
}

func TestBudgetAtomicReservationAndTransferBetweenBlocks(t *testing.T) {
	budget := NewBudget()
	left, _ := withBudget(budget.Account(), Limit-100, quotaFile(80, 0))
	right, _ := withBudget(budget.Account(), 0, quotaFile(80, 0))
	usage(t, left, Limit-100)
	usage(t, right, Limit-100)
	budget.Ready()
	type attempt struct {
		m       *Manager
		request *pb.FileRequest
		err     error
	}
	results := make(chan attempt, 2)
	start := make(chan struct{})
	for _, m := range []*Manager{left, right} {
		go func() {
			<-start
			req, err := m.Next(t.Context(), a)
			results <- attempt{m, req, err}
		}()
	}
	close(start)
	win, lose := <-results, <-results
	if win.request == nil {
		win, lose = lose, win
	}
	if win.err != nil || lose.err != nil || win.request == nil || lose.request != nil || budget.reserved != 80 {
		t.Fatalf("competing reservations: %+v %+v, reserved %d", win, lose, budget.reserved)
	}
	if err := win.m.Reply(t.Context(), a, win.request, &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: make([]byte, 30)}}); err != nil {
		t.Fatal(err)
	}
	if budget.reserved != 50 || budget.used != Limit-70 {
		t.Fatalf("partial block charge %d + %d", budget.used, budget.reserved)
	}
	select {
	case <-lose.m.account.wake:
		t.Fatal("ordinary block woke another conversation")
	default:
	}
	req := next(t, win.m, a, true)
	if budget.reserved != 50 {
		t.Fatal("same file reserved twice")
	}
	win.m.Release(a, win.request)
	if budget.reserved != 50 {
		t.Fatal("stale release freed a live reservation")
	}
	win.m.Release(a, req)
	if budget.reserved != 0 {
		t.Fatal("reservation survived cancellation")
	}
	next(t, lose.m, a, false) // the first 30 bytes are still on disk
	if err := win.m.Clear(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	usage(t, win.m, Limit-100)
	next(t, lose.m, a, true)
}

func TestBudgetReplacementRetainsUsageAndForgetsCallbacks(t *testing.T) {
	budget := NewBudget()
	account := budget.Account()
	one, _ := withBudget(account, Limit-90, quotaFile(60, 60))
	two, _ := withBudget(budget.Account(), 0, quotaFile(40, 0))
	usage(t, one, Limit-30)
	usage(t, two, Limit-30)
	budget.Ready()
	next(t, two, a, false)
	one.DetachBudget()
	next(t, two, a, false)
	// After recovery those 60 bytes live in a read-only archive.
	replacement, _ := withBudget(account, Limit-30, quotaFile(30, 0))
	usage(t, replacement, Limit-30)
	usage(t, two, Limit-30)
	next(t, replacement, a, true)
	next(t, two, a, false)
	oldAccount := two.account
	two.DetachBudget()
	if budget.waiting[oldAccount] {
		t.Fatal("retained a stopped conversation")
	}
	select {
	case <-oldAccount.wake:
	default:
	}
	replacement.DetachBudget()
	select {
	case <-oldAccount.wake:
		t.Fatal("notified stopped conversation")
	default:
	}
	if budget.used != Limit-30 || budget.reserved != 0 {
		t.Fatalf("wrong final usage: %+v", budget)
	}
}

func TestBudgetReleaseAcrossConversationsWithoutLiveSource(t *testing.T) {
	for _, removal := range []string{"clear", "delete", "disconnect"} {
		t.Run(removal, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			var wg sync.WaitGroup
			budget := NewBudget()
			one, d := withBudget(budget.Account(), Limit-100, quotaFile(80, 0))
			two, _ := withBudget(budget.Account(), 0, quotaFile(50, 0))
			usage(t, one, Limit-100)
			usage(t, two, Limit-100)
			budget.Ready()
			req := next(t, one, a, true)
			size := 80
			if removal == "disconnect" {
				size = 30
			}
			if err := one.Reply(ctx, a, req, &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: make([]byte, size)}}); err != nil {
				t.Fatal(err)
			}
			next(t, two, a, false)
			woken, cancel := two.Subscribe()
			defer cancel()
			wg.Go(func() { one.WatchBudget(ctx) })
			wg.Go(func() { two.WatchBudget(ctx) })
			defer func() {
				stop()
				wg.Wait()
				one.DetachBudget()
				two.DetachBudget()
			}()
			switch removal {
			case "clear":
				if err := one.Clear(ctx, first); err != nil {
					t.Fatal(err)
				}
			case "delete":
				one.mu.Lock()
				d.rows = nil
				one.mu.Unlock()
				one.Changed(first)
			case "disconnect":
				one.Peer(a, one.peers[a].live, nil)
			}
			select {
			case <-woken:
			case <-time.After(3 * time.Second):
				t.Fatal("waiting chat missed released bytes")
			}
			next(t, two, a, true)
		})
	}
}

func TestBudgetReleasesInterruptedPartialDownload(t *testing.T) {
	for _, why := range []string{"withdrawn", "space"} {
		t.Run(why, func(t *testing.T) {
			budget := NewBudget()
			one, d := withBudget(budget.Account(), Limit-100, quotaFile(80, 0))
			two, _ := withBudget(budget.Account(), 0, quotaFile(50, 0))
			usage(t, one, Limit-100)
			usage(t, two, Limit-100)
			budget.Ready()
			req := next(t, one, a, true)
			if why == "withdrawn" {
				one.Peer(a, one.peers[a].live, nil)
				usage(t, one, Limit-100)
			}
			next(t, two, a, false)
			if err := one.Reply(t.Context(), a, req, &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: make([]byte, 30)}}); err != nil {
				t.Fatal(err)
			}
			if why == "space" {
				d.free = 0
				next(t, one, a, false)
			}
			if budget.reserved != 0 || budget.used != Limit-70 {
				t.Fatalf("stale partial reservation: %+v", budget)
			}
			next(t, two, a, true)
		})
	}
}

func TestManualTransferDoesNotTrapAutomaticReservations(t *testing.T) {
	b := NewBudget()
	auto, _ := withBudget(b.Account(), Limit-100, quotaFile(80, 0))
	manual, _ := withBudget(b.Account(), 0, quotaFile(40, 0))
	small, _ := withBudget(b.Account(), 0, quotaFile(20, 0))
	for _, m := range []*Manager{auto, manual, small} {
		usage(t, m, Limit-100)
	}
	b.Ready()
	write := func(m *Manager, req *pb.FileRequest, n int) {
		t.Helper()
		if err := m.Reply(t.Context(), a, req, &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: make([]byte, n)}}); err != nil {
			t.Fatal(err)
		}
	}
	write(auto, next(t, auto, a, true), 30)
	if err := manual.Fetch(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	req := next(t, manual, a, true)
	next(t, auto, a, false)
	write(manual, req, 40)
	if b.reserved != 0 {
		t.Fatal("reservation held by an interrupted download")
	}
	next(t, small, a, true)
}

func TestPartialReservationWinsOverUnclaimedPriority(t *testing.T) {
	bgt := NewBudget()
	other := quotaFile(77, 0)
	other.ID = second
	m, d := withBudget(bgt.Account(), Limit-100, quotaFile(60, 0), other)
	bgt.Ready()
	req := next(t, m, a, true)
	if err := m.Reply(t.Context(), a, req, &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: make([]byte, 10)}}); err != nil {
		t.Fatal(err)
	}
	// A partial record becomes visible with more bytes saved, but no
	// claim on the remaining budget.
	d.rows[1].Saved = 20
	next(t, m, a, true)
	if bgt.reserved != 50 {
		t.Fatalf("reservation %d", bgt.reserved)
	}
}

func TestBudgetDetachOnlyOnce(t *testing.T) {
	budget := NewBudget()
	account := budget.Account()
	m, _ := withBudget(account, 0, quotaFile(80, 0))
	m.DetachBudget()
	m.DetachBudget()
	if budget.unknown != 0 || m.account != nil {
		t.Fatal("account not retired cleanly")
	}
	live, _ := withBudget(account, 0, quotaFile(50, 0))
	budget.Ready()
	next(t, live, a, true)
	m.DetachBudget()
	if budget.reserved != 50 {
		t.Fatal("stale manager modified current reservation")
	}
}

func TestOwnFileRequiresDiskButNotDownloadQuota(t *testing.T) {
	budget := NewBudget()
	local := quotaFile(80, 0)
	local.Author, local.Local = self, true
	m, d := withBudget(budget.Account(), Limit, local)
	budget.Ready()
	req := next(t, m, a, true)
	if budget.reserved != 0 {
		t.Fatal("outgoing copy consumed download budget")
	}
	m.Release(a, req)
	d.free = 20
	next(t, m, a, false)
	state(t, m, 0, "space", Limit)
}

func TestBudgetCompletionRechecksSmallerFileInSameQueue(t *testing.T) {
	t.Run("automatic", func(t *testing.T) { checkCompletion(t, false) })
	t.Run("manual", func(t *testing.T) { checkCompletion(t, true) })
}
func checkCompletion(t *testing.T, manual bool) {
	budget := NewBudget()
	small := quotaFile(20, 0)
	small.ID = second
	waiting, _ := withBudget(budget.Account(), Limit-100, quotaFile(80, 30), small)
	waiting.Peer(a, make(chan struct{}), []ID{first, second})
	other, _ := withBudget(budget.Account(), 0, quotaFile(40, 0))
	usage(t, waiting, Limit-70)
	usage(t, other, Limit-70)
	budget.Ready()

	if manual {
		if err := other.Fetch(t.Context(), first); err != nil {
			t.Fatal(err)
		}
	}
	// This reservation leaves only 30 bytes. The partial file needs 50,
	// so the queue must yield until the other download releases or commits.
	request := next(t, other, a, true)
	next(t, waiting, a, false)
	if !budget.waiting[waiting.account] {
		t.Fatal("queue did not wait for the competing reservation")
	}
	for block := range 4 {
		if block > 0 {
			request = next(t, other, a, true)
		}
		packet := &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: make([]byte, 10)}}
		if err := other.Reply(t.Context(), a, request, packet); err != nil {
			t.Fatal(err)
		}
		if block < 3 {
			select {
			case <-waiting.account.wake:
				t.Fatal("ordinary block woke an unrelated queue")
			default:
			}
		}
	}
	select {
	case <-waiting.account.wake:
	default:
		t.Fatal("completed reservation left the smaller file asleep")
	}
	if budget.waiting[waiting.account] {
		t.Fatal("completed reservation retained a previous waiter")
	}
	if req := next(t, waiting, a, true); ID(req.RecordId) != second {
		t.Fatal("oversized partial file stalled a smaller download")
	}
	if !budget.waiting[waiting.account] {
		t.Fatal("partial file must be waiting before the late release")
	}
	other.Release(a, request)
	select {
	case <-waiting.account.wake:
		t.Fatal("late release woke the same waiter twice")
	default:
	}

	// The partial file is still waiting on the global limit. Reclaiming
	// the competing download must allow both files to fit.
	if err := other.Clear(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	usage(t, other, Limit-70)
	select {
	case <-waiting.account.wake:
	default:
		t.Fatal("clearing another chat did not wake the partial file")
	}
	if req := next(t, waiting, a, true); ID(req.RecordId) != first {
		t.Fatal("partial file did not resume")
	}
}

func TestBudgetLocalLimitCannotBeFixedByAnotherChat(t *testing.T) {
	budget := NewBudget()
	full, _ := withBudget(budget.Account(), Limit-10, quotaFile(30, 0))
	other, _ := withBudget(budget.Account(), 0, quotaFile(50, 50))
	usage(t, full, Limit-10)
	usage(t, other, Limit+40)
	budget.Ready()
	next(t, full, a, false)
	if err := other.Clear(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	usage(t, other, Limit-10)
	select {
	case <-full.account.wake:
		t.Fatal("unrelated cleanup cannot free this chat's own storage")
	default:
	}
	next(t, full, a, false)
}

func TestReleaseDeletedAccountWakesBlockedConversationOnce(t *testing.T) {
	b := NewBudget()
	removed := b.Account()
	one, _ := withBudget(removed, Limit-100, quotaFile(60, 60))
	two, _ := withBudget(b.Account(), 10, quotaFile(50, 0))
	usage(t, one, Limit-40)
	usage(t, two, Limit-30)
	b.Ready()
	one.DetachBudget()
	next(t, two, a, false)
	removed.Release()
	select {
	case <-two.account.wake:
	default:
		t.Fatal("deleting a history did not wake the waiting chat")
	}
	removed.Release()
	usage(t, two, 10)
	next(t, two, a, true)
}

func TestDeleteBeforeFirstMeasurementUnblocksOtherDownloads(t *testing.T) {
	b := NewBudget()
	removed := b.Account()
	one, _ := withBudget(removed, 0)
	two, _ := withBudget(b.Account(), 0, quotaFile(50, 0))
	usage(t, two, 0)
	b.Ready()
	next(t, two, a, false)
	one.DetachBudget()
	removed.Release()
	next(t, two, a, true)
}
