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

	// A transient disconnect is not proof of shutdown. The test device
	// waits on this loopback channel for one byte after the desktop stops.
	stopped, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	check(t, err)
	defer stopped.Close()
	_, stopPort, err := net.SplitHostPort(stopped.Addr().String())
	check(t, err)

	// Raw instrumentation output includes transient pairing data. Consume
	// it here instead of forwarding the stream to the test log.
	cmd := exec.CommandContext(ctx, "adb", "-s", "emulator-5554", "shell", "am", "instrument", "-w", "-r",
		"-e", "khDesktopPort", port, "-e", "khStopPort", stopPort, "app.kitehop.sample.test/app.kitehop.sample.NativeStorageTest")
	out, err := cmd.StdoutPipe()
	check(t, err)
	check(t, cmd.Start())
	// Keep reading device failures even while waiting for the desktop
	// to finish pairing or receive the reply. Join the reader before Wait.
	scanner := bufio.NewScanner(out)
	lines := make(chan string)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			select {
			case lines <- strings.TrimSpace(scanner.Text()):
			case <-ctx.Done():
				return
			}
		}
	}()
	finished := false
	defer func() {
		if !finished {
			cancel()
		}
		for range lines {
		}
		if err := cmd.Wait(); err != nil && finished {
			t.Error("Android runner failed")
		}
	}()

	const incoming = "Desktop to Android · 桌面"
	const reply = "Android to desktop · 手机"
	digits := regexp.MustCompile(`^[0-9]{6}$`)
	hexID := regexp.MustCompile(`^[a-f0-9]{64}$`)
	const status = "INSTRUMENTATION_STATUS: "
	var sent, phone, replyID string
	var deadline, poll <-chan time.Time
	stage := "pair"
	deviceStage := "launch"
	for {
		var line string
		select {
		case <-ctx.Done():
			t.Fatalf("runner deadline during %s (Android phase: %s)", stage, deviceStage)
		case <-deadline:
			t.Fatalf("desktop timed out during %s (Android phase: %s)", stage, deviceStage)
		case <-added:
			if stage != "confirm" {
				t.Fatal("unexpected pairing result")
			}
			select {
			case <-peer.matched:
			default:
				t.Fatal("device added without matching digits")
			}
			msg, err := peer.SendText(ctx, incoming)
			check(t, err)
			sent = id(msg)
			stage, deadline = "exchange", nil
			continue
		case <-poll:
			// Do not stop the desktop until the signed reply is present.
			rows, err := peer.History(ctx, nil, 4)
			check(t, err)
			poll = time.After(50 * time.Millisecond)
			for _, row := range rows {
				if id(row.ID) == replyID && id(row.Author) == phone && row.Item.GetText() == reply {
					check(t, peer.Stop())
					// Android connects before sending the exchange status.
					check(t, stopped.SetDeadline(time.Now().Add(3*time.Second)))
					signal, err := stopped.AcceptTCP()
					check(t, err)
					defer signal.Close()
					check(t, signal.SetWriteDeadline(time.Now().Add(time.Second)))
					_, err = signal.Write([]byte{1})
					check(t, err)
					stage, deadline, poll = "reopen", nil, nil
					break
				}
			}
			continue
		case next, ok := <-lines:
			if !ok {
				if scanner.Err() != nil || stage != "complete" || ctx.Err() != nil {
					t.Fatalf("Android runner ended during %s (Android phase: %s)", stage, deviceStage)
				}
				finished = true
				return
			}
			line = next
		}
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case status + "khCode":
			if stage != "pair" || !digits.MatchString(value) {
				t.Fatal("unexpected confirmation prompt")
			}
			stage, deadline = "confirm", time.After(35*time.Second)
			peer.digits <- value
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
			phone, replyID = ids[0], ids[3]
			stage, deadline, poll = "reply", time.After(20*time.Second), time.After(0)
		case status + "khOffline":
			if stage != "reopen" || value != "verified" {
				t.Fatal("unexpected offline verification")
			}
			stage = "finish"
		case status + "khStage":
			// Only report known test phases, never arbitrary device output.
			switch value {
			case "theme":
				if stage != "pair" || deviceStage != "sample state" {
					t.Fatal("unexpected Android theme check")
				}
				deviceStage = value
			case "message rendering":
				if stage != "pair" || deviceStage != "theme" {
					t.Fatal("unexpected Android message check")
				}
				deviceStage = value
			case "native storage":
				if stage != "pair" || deviceStage != "message rendering" {
					t.Fatal("missing Android rendering checks")
				}
				deviceStage = value
			case "configuration", "sample state", "native reopen",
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
}
