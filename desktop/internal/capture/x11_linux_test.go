//go:build !android && (amd64 || arm64)

package capture

import (
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"io"
	"net"
	"testing"
	"time"

	"github.com/ebitengine/purego"
)

// Exercise the libxcb ABI without ever connecting to a desktop. This local
// fixture advertises two monitors. Real-size data spans many reads, which
// catches sleeps or one readiness wait per chunk on a busy socket.
func TestSyntheticX11(t *testing.T) {
	lib, err := purego.Dlopen("libxcb.so.1", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Skip("no X11 client library")
	}
	defer purego.Dlclose(lib)
	for _, size := range []image.Point{{X: 40, Y: 20}, {X: 2560, Y: 1440}, {X: 3840, Y: 2160}} {
		t.Run(fmt.Sprintf("%dx%d", size.X, size.Y), func(t *testing.T) { testX11Frame(t, size.X, size.Y) })
	}
}

func testX11Frame(t *testing.T, width, height int) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if port <= 6000 {
		t.Fatal("expected ephemeral port")
	}
	t.Setenv("DISPLAY", fmt.Sprintf("127.0.0.1:%d", port-6000))
	t.Setenv("XAUTHORITY", "/dev/null")
	done := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(4 * time.Second))
		done <- syntheticX11(c, width, height)
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	a, b := image.Rect(0, 0, 20, 20), image.Rect(20, 0, 20+width, height)
	f, err := x11(ctx, []Display{{ID: "left", Bounds: a, Physical: a}, {ID: "right", Bounds: b, Physical: b}})
	if err != nil {
		l.Close()
		t.Fatalf("capture: %v, server: %v", err, <-done)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if f.Display.ID != "right" || f.Image.Bounds() != image.Rect(0, 0, width, height) || f.Image.RGBAAt(width-1, height-1) != (color.RGBA{7, 21, 65, 255}) {
		t.Fatal("unexpected frame or pixel order")
	}
	if len(f.Windows) != 1 || f.Windows[0] != image.Rect(0, 2, 17, 16) {
		t.Fatal("wrong window clipping", f.Windows)
	}
}

func syntheticX11(c net.Conn, width, height int) error {
	le := binary.LittleEndian
	var hello [12]byte
	if _, err := io.ReadFull(c, hello[:]); err != nil {
		return err
	}
	if hello[0] != 'l' || le.Uint32(hello[6:]) != 0 {
		return fmt.Errorf("unexpected connection setup")
	}
	setup := make([]byte, 80)
	setup[0], setup[2], setup[6], setup[28] = 1, 11, 18, 1
	le.PutUint32(setup[12:], 0x200000)
	le.PutUint32(setup[16:], 0x1fffff)
	le.PutUint16(setup[26:], 65535)
	setup[40], setup[78] = 1, 24 // root, depth
	le.PutUint16(setup[60:], uint16(width+20))
	le.PutUint16(setup[62:], uint16(height))
	if _, err := c.Write(setup); err != nil {
		return err
	}
	for seq, opcode := range []byte{38, 73, 15, 3, 14} { // QueryPointer, GetImage, QueryTree, GetWindowAttributes, GetGeometry
		var req [4]byte
		if _, err := io.ReadFull(c, req[:]); err != nil {
			return err
		}
		n := int(le.Uint16(req[2:])) * 4
		if req[0] != opcode || n < 8 || n > 20 {
			return fmt.Errorf("unexpected request %v", req)
		}
		body := make([]byte, n-4)
		if _, err := io.ReadFull(c, body); err != nil {
			return err
		}
		reply := make([]byte, 32)
		reply[0], reply[2] = 1, byte(seq+1)
		switch opcode {
		case 38:
			reply[1], reply[16], reply[18] = 1, 22, 5
		case 73:
			if n != 20 || req[1] != 2 || le.Uint16(body[4:]) != 20 || le.Uint16(body[8:]) != uint16(width) || le.Uint16(body[10:]) != uint16(height) {
				return fmt.Errorf("wrong monitor requested")
			}
			reply[1] = 24
			le.PutUint32(reply[4:], uint32(width*height))
			reply = append(reply, make([]byte, 4*width*height)...)
			for i := 32; i < len(reply); i += 4 {
				reply[i], reply[i+1], reply[i+2] = 65, 21, 7
			}
		case 15:
			reply[4], reply[16] = 1, 1
			reply = append(reply, 2, 0, 0, 0)
		case 3:
			reply[4], reply[12], reply[26] = 3, 1, 2
			reply = append(reply, make([]byte, 12)...)
		case 14:
			reply[12], reply[14], reply[16], reply[18] = 17, 2, 20, 14
		}
		if _, err := c.Write(reply); err != nil {
			return err
		}
	}
	// Keep the connection open until the client has consumed the replies.
	_, err := io.Copy(io.Discard, c)
	return err
}
