package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/kitehop-app/kitehop/internal/api"
)

// The server has flushed an event, but hasn't finished the response yet.
type pairingBody struct {
	*strings.Reader
	ctx               context.Context
	reading, finished chan struct{}
	closes            int
}

func (b *pairingBody) Read(p []byte) (int, error) {
	if b.Len() != 0 {
		return b.Reader.Read(p)
	}
	close(b.reading)
	<-b.ctx.Done()
	close(b.finished)
	return 0, b.ctx.Err()
}

func (b *pairingBody) Close() error {
	b.closes++
	return nil
}

func TestPairStreamShutdown(t *testing.T) {
	for _, tc := range []struct {
		op, event string
		want      error
	}{
		{"join", "error", problem("duplicate_chat")},
		{"add", "added", nil},
		{"join", "joined", nil},
		{"add", "matched", problem("busy")},
	} {
		t.Run(tc.event, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				event := `{"type":"` + tc.event + `","name":"Desk"}`
				if tc.event == "error" {
					event = `{"type":"error","error":"duplicate_chat"}`
				}
				b := &pairingBody{
					Reader:   strings.NewReader(event + "\n"),
					reading:  make(chan struct{}),
					finished: make(chan struct{}),
				}
				c := client{http: http.Client{Transport: fileTransport(func(r *http.Request) *http.Response {
					if r.URL.Path == "/answer" {
						// Fail the reply while another read is in progress.
						<-b.reading
						return &http.Response{StatusCode: http.StatusConflict, Body: io.NopCloser(strings.NewReader(`{"error":"busy"}`))}
					}
					b.ctx = r.Context()
					return &http.Response{StatusCode: http.StatusOK, Body: b}
				})}}
				if err := c.pair(ctx, command{name: tc.op}, api.Status{}); err != tc.want {
					t.Fatalf("pair: %v, want %v", err, tc.want)
				}
				if b.closes != 1 {
					t.Fatalf("stream closed %d times before return", b.closes)
				}
				if tc.event == "matched" {
					select {
					case <-b.finished:
					default:
						t.Fatal("returned with a pairing read still pending")
					}
					return
				}
				synctest.Wait()
				select {
				case <-b.reading:
					t.Fatal("read past the terminal pairing event")
				default:
				}
			})
		})
	}
}
