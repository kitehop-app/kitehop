//go:build kitehop_emulator

package core

import (
	"bufio"
	"context"
	"net"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestAndroidEmulator runs only against the disposable AVD started by the
// Android build. No production device, user profile or pairing UI is involved.
func TestAndroidEmulator(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	added := make(chan struct{}, 1)
	peer := oldDevice(t, func() { added <- struct{}{} })
	_, port, err := net.SplitHostPort(peer.Addr())
	check(t, err)

	// Raw instrumentation output includes transient pairing data. Consume
	// it here instead of forwarding the stream to the test log.
	cmd := exec.CommandContext(ctx, "adb", "-s", "emulator-5554", "shell", "am", "instrument", "-w", "-r",
		"-e", "khDesktopPort", port, "app.kitehop.sample.test/app.kitehop.sample.NativeStorageTest")
	out, err := cmd.StdoutPipe()
	check(t, err)
	check(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()

	const incoming = "Desktop to Android · 桌面"
	const reply = "Android to desktop · 手机"
	digits := regexp.MustCompile(`^[0-9]{6}$`)
	hexID := regexp.MustCompile(`^[a-f0-9]{64}$`)
	const status = "INSTRUMENTATION_STATUS: "
	var sent string
	stage := "pair"
	deviceStage := "launch"
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case status + "khCode":
			if stage != "pair" || !digits.MatchString(value) {
				t.Fatal("unexpected confirmation prompt")
			}
			peer.digits <- value
			select {
			case <-added:
			case <-ctx.Done():
				t.Fatal("pairing canceled or timed out")
			case <-time.After(35 * time.Second):
				t.Fatal("pairing did not finish")
			}
			select {
			case <-peer.matched:
			default:
				t.Fatal("device added without matching digits")
			}
			msg, err := peer.SendText(ctx, incoming)
			check(t, err)
			sent = id(msg)
			stage = "exchange"
		case status + "khExchange":
			ids := strings.Split(value, ":")
			if stage != "exchange" || len(ids) != 4 {
				t.Fatal("unexpected exchange status")
			}
			for _, field := range ids {
				if !hexID.MatchString(field) {
					t.Fatal("invalid device or message ID")
				}
			}
			if ids[0] == ids[1] || ids[1] != id(peer.ID()) || ids[2] != sent || ids[2] == ids[3] {
				t.Fatal("desktop message or author mismatch")
			}
			// Do not stop the desktop until the signed reply is present.
			deadline := time.Now().Add(20 * time.Second)
			for {
				rows, err := peer.History(ctx, nil, 4)
				check(t, err)
				found := false
				for _, row := range rows {
					if id(row.ID) == ids[3] && id(row.Author) == ids[0] && row.Item.GetText() == reply {
						found = true
					}
				}
				if found {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("Android reply did not match desktop history")
				}
				select {
				case <-ctx.Done():
					t.Fatal("sync canceled or timed out")
				case <-time.After(50 * time.Millisecond):
				}
			}
			check(t, peer.Stop())
			stage = "reopen"
		case status + "khOffline":
			if stage != "reopen" || value != "verified" {
				t.Fatal("unexpected offline verification")
			}
			stage = "finish"
		case status + "khStage":
			// Only report known test phases, never arbitrary device output.
			switch value {
			case "configuration", "sample state", "native storage", "native reopen",
				"opening test device", "starting pairing", "pairing code", "desktop confirmation",
				"authenticated desktop message", "sending reply", "desktop shutdown", "offline reopen":
				deviceStage = value
			default:
				t.Fatal("unexpected Android phase")
			}
		case status + "khFailureLine":
			if regexp.MustCompile(`^[1-9][0-9]{0,3}$`).MatchString(value) {
				t.Fatalf("Android failed during %s at test line %s", deviceStage, value)
			}
			t.Fatal("Android reported a test failure")
		default:
			if strings.HasPrefix(line, "INSTRUMENTATION_CODE:") {
				if stage != "finish" || line != "INSTRUMENTATION_CODE: -1" {
					t.Fatalf("instrumentation failed during %s (Android phase: %s)", stage, deviceStage)
				}
				stage = "complete"
			}
		}
	}
	if lines.Err() != nil || cmd.Wait() != nil || stage != "complete" {
		t.Fatalf("Android runner ended during %s (Android phase: %s)", stage, deviceStage)
	}
}
