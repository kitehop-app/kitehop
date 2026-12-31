package main

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/kitehop-app/kitehop/internal/browser"
)

func TestNativePanelLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := &view{closed: make(chan struct{})}
		queue := make(chan func(), 4)
		hidden := 0
		update := func(id string) {
			v.panelSeq++
			p := browser.WebPanel{Active: id, Seq: v.panelSeq}
			v.watchPanel(p, browser.WebStatus{}, func() { hidden++ }, func(f func()) { queue <- f })
		}
		update("a")
		time.Sleep(7 * time.Second)
		synctest.Wait()
		late := <-queue
		update("b")
		late()
		if hidden != 0 {
			t.Fatal("stale timeout hid a new tab")
		}
		time.Sleep(5 * time.Second)
		update("b")
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if len(queue) != 0 {
			t.Fatal("expired a live tab")
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		(<-queue)()
		if hidden != 1 {
			t.Fatal("renderer loss left a stale view visible")
		}
		update("a")
		update("")
		time.Sleep(7 * time.Second)
		synctest.Wait()
		if len(queue) != 0 {
			t.Fatal("hidden tab still polling")
		}
		update("c")
		close(v.closed)
		time.Sleep(7 * time.Second)
		synctest.Wait()
		if len(queue) != 0 {
			t.Fatal("released owner received a callback")
		}
	})
}
