package node_test

import (
	"strings"
	"testing"

	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/transfer"
)

func TestSharedDownloadUsageAcrossRecoveryAndRestart(t *testing.T) {
	ctx := t.Context()
	budget := transfer.NewBudget()
	join := func() chat {
		t.Helper()
		src, dst := config(t), config(t)
		dst.Downloads = budget
		sender, receiver := start(t, src), start(t, dst)
		_, err := sender.CreateGroup(ctx, "Source")
		check(t, err)
		check(t, sender.OpenWindow(ctx))
		check(t, receiver.Join(ctx, sender.Addr(), "Receiver", src.PairUI.(*prompts)))
		wait(t, "connection", func() bool { return deviceOnline(sender, receiver) })
		return chat{sender, receiver, src, dst}
	}
	left, right := join(), join()
	const content = "only the first conversation receives this file"
	const bytes = uint64(len(content))
	key, err := left.host.SendFile(ctx, strings.NewReader(content), "left.txt", "", nil)
	check(t, err)
	wait(t, "initial download gate", func() bool {
		files, _, err := left.device.Files(ctx)
		check(t, err)
		if len(files) == 0 {
			return false
		}
		if files[0].Saved != 0 {
			t.Fatal("received data before all chats were ready")
		}
		return files[0].State == "limit"
	})
	budget.Ready()
	wait(t, "shared accounting without sharing content", func() bool {
		files, used, err := right.device.Files(ctx)
		check(t, err)
		if len(files) != 0 {
			t.Fatal("attachment appeared in another chat")
		}
		return used == bytes
	})
	// Remove the remote source before recovery so only the archived copy
	// consumes space, even once ordinary history has synchronized again.
	left.revoke(t)
	_, err = left.host.Delete(ctx, key)
	check(t, err)
	check(t, left.device.Rejoin(ctx, left.host.Addr(), "Receiver", left.window(t)))
	wait(t, "archived download", func() bool {
		files, used, err := left.device.Files(ctx)
		check(t, err)
		return len(files) == 0 && used == bytes
	})
	for _, n := range []*node.Node{left.host, right.host, left.device, right.device} {
		check(t, n.Stop())
	}
	budget = transfer.NewBudget()
	left.deviceCfg.Downloads = budget
	right.deviceCfg.Downloads = budget
	right.device = start(t, right.deviceCfg)
	left.device = start(t, left.deviceCfg)
	budget.Ready()
	wait(t, "offline archive accounting at startup", func() bool {
		files, used, err := right.device.Files(ctx)
		check(t, err)
		return len(files) == 0 && used == bytes
	})
}
