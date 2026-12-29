package core

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/record"
)

// StartAdd opens one primary pairing window. A history choice is never
// inferred from the previous attempt, even after cancellation.
func (d *Device) StartAdd(name, history string) error {
	if !d.begin() {
		return errClosed
	}
	defer d.ops.Done()
	if (history != "all" && history != "new") || strings.TrimSpace(name) == "" || record.CheckDeviceName(name) != nil {
		return errInput
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed() {
		return errClosed
	}
	if d.active != nil {
		return errBusy
	}
	if _, pending := d.n.Pending(); pending {
		return errInvalidState
	}
	if _, grouped := d.n.Group(); !grouped {
		if _, err := d.n.CreateGroup(d.ctx, name); err != nil {
			return errUnavailable
		}
	}
	ctx, cancel := context.WithTimeout(d.ctx, 5*time.Minute)
	a := &attempt{device: d, adding: true, ctx: ctx, cancel: cancel}
	d.active = a
	d.state = progress{Step: "connecting"}
	d.ops.Go(func() {
		defer cancel()
		b, _ := json.Marshal(map[string]string{"history": history})
		_, err := d.invoke(ctx, "POST", "/chats/"+d.server.PrimaryID()+"/pair-device", "application/json", strings.NewReader(string(b)), a)
		d.mu.Lock()
		defer d.mu.Unlock()
		d.active = nil
		if d.state.Step == "added" || d.state.Step == "failed" {
			return
		}
		code := "unavailable"
		if ctx.Err() == context.Canceled {
			code = "canceled"
		} else if ctx.Err() == context.DeadlineExceeded {
			code = "timeout"
		} else if err == errClosed {
			code = "closed"
		}
		d.state = progress{Step: "failed", Error: code}
	})
	return nil
}

func (a *attempt) answerPrompt(token, answer string) error {
	data, _ := json.Marshal(api.Input{Prompt: token, Answer: answer})
	_, err := a.device.json(a.ctx, "POST", "/chats/"+a.device.server.PrimaryID()+"/answer", "application/json", strings.NewReader(string(data)))
	return err
}

// The local dialog writes one complete JSON event at a time.
func (a *attempt) Write(b []byte) (int, error) {
	var ev api.Event
	if json.Unmarshal(b, &ev) != nil {
		return 0, errInput
	}
	d := a.device
	d.mu.Lock()
	if d.active != a || a.ctx.Err() != nil {
		d.mu.Unlock()
		return 0, errInvalidState
	}
	switch ev.Type {
	case "waiting":
		d.state = progress{Step: "waiting_join"}
	case "digits":
		d.state = progress{Step: "digits", Token: ev.Prompt}
	case "matched":
		d.state = progress{Step: "matched", Token: ev.Prompt}
	case "added":
		d.state = progress{Step: "added", Restore: ev.Restore, Replacement: ev.ID, Error: ev.Error}
	case "network":
	default:
		d.state = progress{Step: "failed", Error: ev.Error}
	}
	d.mu.Unlock()
	return len(b), nil
}

// SubmitDigits consumes only the current six-digit prompt.
func (d *Device) SubmitDigits(token, digits string) error {
	if !d.begin() {
		return errClosed
	}
	defer d.ops.Done()
	if len(digits) != 6 || strings.Trim(digits, "0123456789") != "" {
		return errInput
	}
	d.mu.Lock()
	a := d.active
	if a == nil || !a.adding || token == "" || d.state.Step != "digits" || d.state.Token != token || a.ctx.Err() != nil {
		d.mu.Unlock()
		return errInvalidState
	}
	d.state = progress{Step: "connecting"}
	d.mu.Unlock()
	return a.answerPrompt(token, digits)
}

// AcknowledgeMatch is sent by the native view only after the result is
// visible. A canceled view cannot approve the next pairing attempt.
func (d *Device) AcknowledgeMatch(token string) error {
	if !d.begin() {
		return errClosed
	}
	defer d.ops.Done()
	d.mu.Lock()
	a := d.active
	if a == nil || !a.adding || token == "" || d.state.Step != "matched" || d.state.Token != token || a.ctx.Err() != nil {
		d.mu.Unlock()
		return errInvalidState
	}
	d.state.Token = ""
	d.mu.Unlock()
	return a.answerPrompt(token, "displayed")
}
