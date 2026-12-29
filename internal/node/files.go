package node

import (
	"context"
	"io"

	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/transfer"
	"github.com/kitehop-app/kitehop/internal/wire"
)

// SendFile copies the source before publishing anything. Interrupt must
// unblock a pending Read if the device is shut down or replaced.
func (n *Node) SendFile(ctx context.Context, src io.Reader, name, caption string, interrupt func()) (ID, error) {
	r, err := n.acquire(ctx)
	if err != nil {
		return ID{}, err
	}
	defer r.wg.Done()
	if !r.links.Members().Current[r.home.Key().ID()] {
		return ID{}, wire.Membership
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() {
		defer close(done)
		cancel()
		if interrupt != nil {
			interrupt()
		}
	})
	defer func() {
		if !stop() {
			<-done
		}
	}()
	file, err := r.home.Config().Store.StageFile(ctx, src)
	if err != nil {
		return ID{}, err
	}
	defer file.Discard(context.WithoutCancel(ctx))
	return r.syncer.SendFile(ctx, file, transfer.Name(name), "application/octet-stream", caption)
}

func (n *Node) Files(ctx context.Context) ([]transfer.File, uint64, error) {
	r, err := n.acquireRead(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer r.readers.Done()
	return r.files.Files(ctx)
}

func (n *Node) FetchFile(ctx context.Context, id ID) error {
	r, err := n.acquire(ctx)
	if err != nil {
		return err
	}
	defer r.wg.Done()
	return r.files.Fetch(ctx, id)
}

func (n *Node) ClearFile(ctx context.Context, id ID) error {
	r, err := n.acquire(ctx)
	if err != nil {
		return err
	}
	defer r.wg.Done()
	return r.files.Clear(ctx, id)
}

// Read one verified part per acquisition so a blocked writer cannot hold
// an identity open. Bind the context before reading the first part.
func (n *Node) FilePart(ctx context.Context, id ID, index *uint32) ([]byte, error) {
	r, err := n.acquireRead(ctx)
	if err != nil {
		return nil, err
	}
	defer r.readers.Done()
	db := r.home.Config().Store
	f, err := db.FileState(ctx, id)
	if err != nil {
		return nil, err
	}
	set := r.links.Members()
	if !set.Current[r.home.Key().ID()] || !set.Reachable[f.Author] {
		return nil, store.ErrFileUnavailable
	}
	return db.FilePart(ctx, id, index)
}
