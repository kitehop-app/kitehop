package winboard

import (
	"crypto/rand"
	"runtime"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/relay"
	"golang.org/x/sys/windows"
)

var (
	user32     = windows.NewLazySystemDLL("user32.dll")
	kernel32   = windows.NewLazySystemDLL("kernel32.dll")
	sequence   = user32.NewProc("GetClipboardSequenceNumber")
	register   = user32.NewProc("RegisterClipboardFormatW")
	create     = user32.NewProc("CreateWindowExW")
	destroy    = user32.NewProc("DestroyWindow")
	open       = user32.NewProc("OpenClipboard")
	closeBoard = user32.NewProc("CloseClipboard")
	available  = user32.NewProc("IsClipboardFormatAvailable")
	getData    = user32.NewProc("GetClipboardData")
	empty      = user32.NewProc("EmptyClipboard")
	setData    = user32.NewProc("SetClipboardData")
	alloc      = kernel32.NewProc("GlobalAlloc")
	free       = kernel32.NewProc("GlobalFree")
	size       = kernel32.NewProc("GlobalSize")
	lock       = kernel32.NewProc("GlobalLock")
	unlock     = kernel32.NewProc("GlobalUnlock")
	move       = kernel32.NewProc("RtlMoveMemory")
)

type native struct{ ready bool }

func New() *Board {
	format := func(name string) uintptr {
		s, _ := windows.UTF16PtrFromString(name)
		id, _, _ := register.Call(uintptr(unsafe.Pointer(s)))
		return id
	}
	b := &Board{png: format("PNG"), exclude: format("ExcludeClipboardContentFromMonitorProcessing"), source: format("KiteHop.ClipboardSource")}
	b.clipboard = native{b.png != 0 && b.exclude != 0 && b.source != 0}
	rand.Read(b.marker[:])
	if stop, err := windows.CreateEvent(nil, 1, 0, nil); err == nil {
		b.listen(
			func(hint func()) { watch(stop, hint) },
			func() { windows.SetEvent(stop) },
			func() { windows.CloseHandle(stop) },
		)
	}
	return b
}

func (n native) Version() (uint64, error) {
	v, _, _ := sequence.Call()
	if !n.ready || v == 0 {
		return 0, relay.ErrUnavailable
	}
	return uint64(uint32(v)), nil
}

func messageWindow() uintptr {
	class, _ := windows.UTF16PtrFromString("STATIC")
	hwnd, _, _ := create.Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, ^uintptr(2), 0, 0, 0)
	return hwnd
}

// The listener owns a dedicated message-only window. Waiting on a separate
// event lets Close interrupt an idle pump without posting to a stale HWND.
func watch(stop windows.Handle, hint func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd := messageWindow()
	if hwnd == 0 {
		return
	}
	defer destroy.Call(hwnd)
	if ok, _, _ := user32.NewProc("AddClipboardFormatListener").Call(hwnd); ok == 0 {
		return
	}
	defer user32.NewProc("RemoveClipboardFormatListener").Call(hwnd)

	wait := user32.NewProc("MsgWaitForMultipleObjectsEx")
	peek := user32.NewProc("PeekMessageW")
	const (
		postedOrSent   = 0x48   // QS_POSTMESSAGE | QS_SENDMESSAGE
		inputAvailable = 4      // MWMO_INPUTAVAILABLE
		remove         = 1      // PM_REMOVE
		update         = 0x031D // WM_CLIPBOARDUPDATE
	)
	var msg struct {
		window         uintptr
		message        uint32
		wParam, lParam uintptr
		time           uint32
		x, y           int32
		private        uint32
	}
	for {
		result, _, _ := wait.Call(1, uintptr(unsafe.Pointer(&stop)), windows.INFINITE, postedOrSent, inputAvailable)
		if result != 1 { // Stop event or wait failure.
			return
		}
		if ok, _, _ := peek.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, remove); ok != 0 && msg.window == hwnd && msg.message == update {
			hint()
		}
	}
}

func (n native) open(write bool, f func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var hwnd uintptr
	if write {
		// EmptyClipboard requires a non-null owner. A message-only STATIC
		// window works even when the main window has been destroyed.
		hwnd = messageWindow()
		if hwnd == 0 {
			return relay.ErrUnavailable
		}
		defer destroy.Call(hwnd)
	}
	if ok, _, _ := open.Call(hwnd); ok == 0 {
		return relay.ErrBusy
	}
	defer closeBoard.Call()
	return f()
}

func (native) get(format uintptr, limit int) ([]byte, error) {
	if ok, _, _ := available.Call(format); ok == 0 {
		return nil, nil
	}
	h, _, _ := getData.Call(format)
	if h == 0 {
		return nil, relay.ErrUnavailable
	}
	length, _, _ := size.Call(h)
	if length == 0 {
		return nil, nil
	}
	p, _, _ := lock.Call(h)
	if p == 0 {
		return nil, relay.ErrUnavailable
	}
	defer unlock.Call(h)
	// Each decoder verifies that the complete item fits in this prefix.
	data := make([]byte, min(length, uintptr(limit)))
	move.Call(uintptr(unsafe.Pointer(&data[0])), p, uintptr(len(data)))
	return data, nil
}

func (native) replace(items []entry) error {
	handles := make([]uintptr, len(items))
	defer func() {
		for _, h := range handles {
			if h != 0 {
				free.Call(h)
			}
		}
	}()
	// Prepare every movable block before clearing the previous clipboard.
	for i, item := range items {
		h, _, _ := alloc.Call(0x42, uintptr(len(item.data))) // GMEM_MOVEABLE | GMEM_ZEROINIT
		if h == 0 {
			return relay.ErrUnavailable
		}
		handles[i] = h
		p, _, _ := lock.Call(h)
		if p == 0 {
			return relay.ErrUnavailable
		}
		move.Call(p, uintptr(unsafe.Pointer(&item.data[0])), uintptr(len(item.data)))
		unlock.Call(h)
	}
	if ok, _, _ := empty.Call(); ok == 0 {
		return relay.ErrUnavailable
	}
	for i, item := range items {
		if ok, _, _ := setData.Call(item.id, handles[i]); ok == 0 {
			return relay.ErrUnavailable
		}
		handles[i] = 0 // ownership transferred to Windows
	}
	return nil
}
