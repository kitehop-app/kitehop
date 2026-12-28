package node

import "context"

// CleanupForTest runs the same maintenance as the background syncer without
// waiting for its minute-long tick. Keep the runtime alive for the entire call.
func (n *Node) CleanupForTest(ctx context.Context) error {
	r, err := n.acquire(ctx)
	if err != nil {
		return err
	}
	defer r.wg.Done()
	return r.home.Config().Store.Cleanup(ctx)
}
