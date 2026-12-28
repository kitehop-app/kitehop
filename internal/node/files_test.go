package node_test

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/store"
)

// A reader may still hold a snapshot after the deletion commits. Require
// cleanup to finish before proceeding. Never reissue the write or ignore an
// underlying filesystem or database error wrapped with ErrCleanupPending.
func checkFileCleanup(t *testing.T, n *node.Node, err error) {
	t.Helper()
	if err != store.ErrCleanupPending {
		check(t, err)
		return
	}
	wait(t, "committed file cleanup", func() bool {
		err := n.CleanupForTest(t.Context())
		if err == store.ErrCleanupPending {
			return false
		}
		check(t, err)
		return true
	})
}

func TestFileFromAnotherHolder(t *testing.T) {
	ctx := t.Context()
	ca, cb, cc := config(t), config(t), config(t)
	a, b, c := start(t, ca), start(t, cb), start(t, cc)
	_, err := a.CreateGroup(ctx, "Sender")
	check(t, err)
	check(t, a.OpenWindow(ctx))
	check(t, b.Join(ctx, a.Addr(), "Relay", ca.PairUI.(*prompts)))
	check(t, b.OpenWindow(ctx))
	check(t, c.Join(ctx, b.Addr(), "Receiver", cb.PairUI.(*prompts)))
	aID := a.ID()
	data := []byte("only the original sender starts with a copy")
	id, err := a.SendFile(ctx, bytes.NewReader(data), "photo.jpg", "caption", nil)
	check(t, err)
	ready := func(n, holder *node.Node) bool {
		files, used, err := n.Files(ctx)
		check(t, err)
		return len(files) == 1 && files[0].ID == id && files[0].Author == aID && files[0].Complete && used == uint64(len(data)) && slices.Contains(files[0].Holders, holder.ID())
	}
	wait(t, "C to receive the file via B", func() bool { return ready(b, a) && ready(c, b) })
	check(t, a.Stop())
	checkFileCleanup(t, b, b.ClearFile(ctx, id))
	wait(t, "C to see the last copy", func() bool {
		files, _, err := c.Files(ctx)
		check(t, err)
		return len(files) == 1 && len(files[0].Holders) == 0
	})
	if _, err = b.FilePart(ctx, id, nil); !errors.Is(err, store.ErrFileUnavailable) {
		t.Fatal(err)
	}
	if rows := history(t, b); len(rows) != 1 || rows[0].Item.GetText() != "caption" {
		t.Fatal("clearing changed history")
	}
	check(t, b.FetchFile(ctx, id))
	wait(t, "B to recover the copy from C", func() bool { return ready(b, c) })
	got, err := b.FilePart(ctx, id, new(uint32))
	check(t, err)
	if !bytes.Equal(got, data) {
		t.Fatal("recovered wrong bytes")
	}
	_, err = c.Delete(ctx, id)
	checkFileCleanup(t, c, err)
	wait(t, "deletion on both devices", func() bool {
		for _, n := range []*node.Node{b, c} {
			files, used, err := n.Files(ctx)
			check(t, err)
			if len(files) != 0 || used != 0 {
				return false
			}
		}
		return true
	})
}
