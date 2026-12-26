package seal

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestSeal(t *testing.T) {
	key := make([]byte, KeySize)
	rand.Read(key)
	box, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(key[:KeySize-1]); err == nil {
		t.Fatal("accepted a short key")
	}
	id := []byte("abc")
	for _, plain := range [][]byte{nil, []byte("secret\x00data")} {
		obj := box.Seal("p", id, plain)
		if obj[0] != 1 || len(obj) != 1+24+len(plain)+16 || bytes.Equal(obj, box.Seal("p", id, plain)) {
			t.Fatal("unexpected format or repeated nonce")
		}
		got, err := box.Open("p", id, obj)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("round trip: %v", err)
		}
		reject := func(b *Box, purpose string, id, data []byte) {
			t.Helper()
			if p, err := b.Open(purpose, id, data); err != ErrInvalid || p != nil {
				t.Fatalf("invalid object returned %d bytes, %v", len(p), err)
			}
		}
		key[0] ^= 1
		other, err := New(key)
		if err != nil {
			t.Fatal(err)
		}
		key[0] ^= 1
		reject(other, "p", id, obj)
		reject(box, "q", id, obj)
		reject(box, "p", id[1:], obj)
		reject(box, "pa", id[1:], obj)
		for i := range obj {
			reject(box, "p", id, obj[:i])
			bad := bytes.Clone(obj)
			bad[i] ^= 1
			reject(box, "p", id, bad)
		}
	}
}
