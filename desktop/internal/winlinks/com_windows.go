package winlinks

import (
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/combridge"
	"golang.org/x/sys/windows"
)

// Use the public loader and COM callback lifetime manager directly. The
// generated Go convenience methods in v1.0.23 pass several scalar arguments
// (including HWND and BOOL) by address. Slots below follow WebView2.h,
// including inherited methods, on Windows/amd64.
type object struct{ table *[119]uintptr }

//go:uintptrescapes
func (o *object) call(slot int, args ...uintptr) bool {
	if o == nil {
		return false
	}
	hr, _, _ := syscall.SyscallN(o.table[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return int32(hr) >= 0
}

func (o *object) release() {
	if o != nil {
		o.call(2)
	}
}

func (o *object) query(id string) *object {
	guid, err := windows.GUIDFromString(id)
	if err != nil {
		return nil
	}
	var result *object
	if !o.call(0, uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&result))) {
		return nil
	}
	return result
}

func (o *object) get(slot int) *object {
	var result *object
	if !o.call(slot, uintptr(unsafe.Pointer(&result))) {
		return nil
	}
	return result
}

func (o *object) text(slot int) string {
	var value *uint16
	if !o.call(slot, uintptr(unsafe.Pointer(&value))) || value == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(value))
	return windows.UTF16PtrToString(value)
}

func (o *object) putText(slot int, text string) bool {
	value, err := windows.UTF16PtrFromString(text)
	return err == nil && o.call(slot, uintptr(unsafe.Pointer(value)))
}

func (o *object) number(slot int) uint32 {
	var value uint32
	if !o.call(slot, uintptr(unsafe.Pointer(&value))) {
		return 0
	}
	return value
}

func (o *object) setFlag(slot int, value uint32) bool {
	var actual uint32
	return o.call(slot, uintptr(value)) && o.call(slot-1, uintptr(unsafe.Pointer(&actual))) && actual == value
}

// Register a distinct interface once per event type. A COM-held reference
// keeps its callback alive even if the tab closes before creation completes.
type callback func(uintptr, *object)

func register[T ~func(uintptr, *object)](id string) {
	combridge.RegisterVTable[combridge.IUnknown, T]("{"+id+"}", func(self, first uintptr, args *object) uintptr {
		combridge.Resolve[T](self)(first, args)
		return 0
	})
}

func listen[T ~func(uintptr, *object)](obj *object, slot int, fn T) bool {
	handler := combridge.New[T](fn)
	defer handler.Close()
	var token int64
	return obj.call(slot, handler.Ref(), uintptr(unsafe.Pointer(&token)))
}

type (
	responseReceived callback
	created          callback
	navigation       callback
	completed        callback
	permission       callback
	popup            callback
	download         callback
	external         callback
	clientCert       callback
	authentication   callback
	failure          callback
	accelerator      callback
)

func init() {
	register[responseReceived]("7de9898a-24f5-40c3-a2de-d4f458e69828")
	register[created]("6c4819f3-c9b7-4260-8127-c9f5bde7f68c")
	register[navigation]("9adbe429-f36d-432b-9ddc-f8881fbd76e3")
	register[completed]("d33a35bf-1c49-4f98-93ab-006e0533fe1c")
	register[permission]("15e1c6a3-c72a-4df3-91d7-d097fbec6bfd")
	register[popup]("d4c185fe-c81c-4989-97af-2d3fa7ab5651")
	register[download]("efedc989-c396-41ca-83f7-07f845a55724")
	register[external]("74f712e0-8165-43a9-a13f-0cce597e75df")
	register[clientCert]("d7175ba2-bcc3-11eb-8529-0242ac130003")
	register[authentication]("58b4d6c2-18d4-497e-b39b-9a96533fa278")
	register[failure]("79e0aea4-990b-42d9-aa1d-0fcc2e5bc7f1")
	register[accelerator]("b29c7e28-fa79-41a8-8e44-65811c76dcb2")
}
