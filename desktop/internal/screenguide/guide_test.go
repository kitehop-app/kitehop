package screenguide

import "testing"

func TestNoOwner(t *testing.T) {
	for _, zh := range []bool{false, true} {
		if Open(nil, zh) {
			t.Fatal("opened System Settings without an originating window")
		}
		Close(nil)
	}
}
