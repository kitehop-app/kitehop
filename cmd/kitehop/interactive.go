package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/discovery"
)

// Only read once the corresponding prompt arrives. The stream can end while
// stdin is blocked; that input then dies with this command, never the next one.
func ask(question string, digits bool) <-chan string {
	answer := make(chan string, 1)
	go func() {
		defer close(answer)
		lines := bufio.NewScanner(os.Stdin)
		for {
			fmt.Fprint(os.Stderr, question)
			if !lines.Scan() {
				return
			}
			v := strings.ToLower(strings.TrimSpace(lines.Text()))
			if digits {
				if len(v) != 6 || strings.Trim(v, "0123456789") != "" {
					fmt.Fprintln(os.Stderr, tr("Enter exactly six digits.", "请输入 6 位数字。"))
					continue
				}
			} else if v != "y" && v != "n" {
				fmt.Fprintln(os.Stderr, tr("Enter y or n.", "请明确输入 y 或 n。"))
				continue
			}
			answer <- v
			return
		}
	}()
	return answer
}

func (c *client) remove(ctx context.Context, st api.Status, target string) error {
	if !st.Grouped {
		return problem("ungrouped")
	}
	var match *api.Device
	for _, d := range st.Devices {
		if d.Name == target || len(target) >= 8 && strings.HasPrefix(d.ID, strings.ToLower(target)) {
			if match != nil {
				return problem("ambiguous")
			}
			match = &d
		}
	}
	if match == nil || !match.Current || match.ID == st.ID {
		return problem("device")
	}
	q := fmt.Sprintf(tr("Remove %s (%s)? This cannot be undone. [y/n] ", "移除 %s（%s）？此操作不能撤销。[y/n] "), safe(match.Name), short(match.ID))
	select {
	case <-ctx.Done():
		return ctx.Err()
	case v := <-ask(q, false):
		if v != "y" {
			return problem("cancel")
		}
	}
	if err := c.action(ctx, "DELETE", "/devices/"+match.ID, nil); err != nil {
		return err
	}
	notice(tr("Device removed.", "已移除设备。"))
	return nil
}

func (c *client) prepareAdd(ctx context.Context, st api.Status) error {
	if st.Pending {
		return problem("pending")
	}
	// Another command can finish setup after our status snapshot. In
	// that case /add still decides whether a pairing window is available.
	err := c.action(ctx, "POST", "/init", &api.Input{})
	if err == problem("grouped") {
		return nil
	}
	return err
}

func showJoinCommands(w io.Writer, addresses []netip.AddrPort) {
	fmt.Fprintln(w, tr("Waiting. Run kitehop join on the new device.", "等待新设备。请在新设备运行 kitehop join。"))
	if len(addresses) == 0 {
		return
	}
	fmt.Fprintln(w, tr("If discovery fails, try a command below on the new device.", "如果自动发现失败，请在新设备上尝试下面的命令。"))
	for _, addr := range addresses {
		if addr.Addr().Is6() {
			// Brackets are shell glob characters.
			fmt.Fprintf(w, "  kitehop join \"%s\"\n", addr)
		} else {
			fmt.Fprintf(w, "  kitehop join %s\n", addr)
		}
	}
}

// A delay is not evidence that discovery failed. Even a direct connection
// can be waiting for the other computer's firewall or pairing window.
func pairingHint(cmd command, pending bool) string {
	switch {
	case cmd.name == "add":
		return tr("Still waiting. Keep this window open and run kitehop join on the new computer.",
			"仍在等待。请保持此窗口打开，在新电脑上运行 kitehop join。")
	case pending:
		return tr("Still checking the pairing result. Keep the original computer online.",
			"仍在查询配对结果，请保持原电脑在线。")
	case cmd.arg != "":
		return tr("Still connecting. Check the address shown by kitehop add and the firewall on the other computer.",
			"仍在连接。请核对另一台电脑上 kitehop add 显示的地址，并检查该电脑的防火墙。")
	case cmd.name == "rejoin":
		return tr("Keep kitehop add open on a trusted computer. To use its address, press Ctrl+C here and run kitehop rejoin HOST:PORT.",
			"请让可信电脑保持运行 kitehop add。如需手动连接，请在这里按 Ctrl+C，再用那边显示的地址运行 kitehop rejoin 地址:端口。")
	default:
		return tr("Keep kitehop add open on the other computer. To try its address, press Ctrl+C here and run the full kitehop join command shown there.",
			"请让另一台电脑保持运行 kitehop add。如需手动连接，请在这里按 Ctrl+C，再运行那边显示的完整 kitehop join 命令。")
	}
}

func rejoinQuestion(st api.Status, cmd command) (string, error) {
	switch {
	case !st.Removed || st.RejoinToken == "":
		return "", problem("rejoin_state")
	case cmd.abandon:
		if !st.RejoinPending {
			return "", problem("rejoin_none")
		}
		return tr("Abandon this pairing? Your history will stay here. The other computer may have added this device already. Check kitehop devices there and remove any unused entry. [y/n] ",
			"放弃这次重新配对？本机历史不变。另一台电脑可能已添加这台设备，请在那边运行 kitehop devices 检查并移除多余的记录。 [y/n] "), nil
	case st.RejoinPending && cmd.arg != "":
		return "", problem("rejoin_pending")
	}
	q := tr("Re-pair this computer?", "重新配对这台电脑？")
	if st.RejoinPending {
		q = tr("Resume the previous pairing and switch if it succeeded?", "继续上次的重新配对，并在确认成功后切换？")
	}
	return q + tr("\nAfter pairing succeeds, your old history will stay read-only on this computer and won't sync to other devices. Their copies of earlier messages may still sync back. If you cancel, pairing times out or the attempt fails, your history and connections stay unchanged.\nContinue? [y/n] ",
		"\n配对成功后，旧历史会保留，但只能在本机查看，不会同步到其他设备。其他设备已有的消息仍可能同步回来。取消、超时或失败时，原来的连接和历史不变。\n继续配对？[y/n] "), nil
}

func (c *client) pair(ctx context.Context, cmd command, st api.Status) error {
	in := &api.Input{Address: cmd.arg}
	pending := st.Pending
	route := cmd.name
	if cmd.name == "add" && cmd.primary {
		in.History = cmd.history
		if in.History == "" {
			q := tr("Share available history in “All devices”? Choose n for new messages only. Other devices must be up to date for that option. [y/n] ", "同步「所有设备」的可用历史吗？选 n 只同步新消息，其他设备也需要升级。[y/n] ")
			select {
			case <-ctx.Done():
				return ctx.Err()
			case answer := <-ask(q, false):
				switch answer {
				case "y":
					in.History = "all"
				case "n":
					in.History = "new"
				default:
					return problem("cancel")
				}
			}
		}
		route = "pair-device"
	}
	if cmd.name == "add" && !st.Grouped && (cmd.primary || c.chat != "") {
		if err := c.prepareAdd(ctx, st); err != nil {
			return err
		}
	}
	if cmd.name == "rejoin" {
		q, err := rejoinQuestion(st, cmd)
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case v := <-ask(q, false):
			if v != "y" {
				return problem("cancel")
			}
		}
		in.Prompt, in.Answer = st.RejoinToken, "y"
		if cmd.abandon {
			if err := c.action(ctx, "POST", "/rejoin/abandon", in); err != nil {
				return err
			}
			notice(tr("Pairing abandoned. Check kitehop devices on the other computer.", "已放弃重新配对，请在另一台电脑运行 kitehop devices 检查设备列表。"))
			return nil
		}
		pending = st.RejoinPending
	}
	// Only the decoder may read or close this response. A concurrent Close
	// can leave a read waiting for the next request on the same connection.
	ctx, cancel := context.WithCancel(ctx)
	body, err := c.request(ctx, "POST", "/"+route, in)
	if err != nil {
		cancel()
		return err
	}
	events := make(chan api.Event)
	done := make(chan struct{})
	defer func() {
		cancel()
		<-done
	}()
	go func() {
		defer close(done)
		defer close(events)
		defer body.Close()
		dec := json.NewDecoder(body)
		for {
			var ev api.Event
			if dec.Decode(&ev) != nil {
				return
			}
			select {
			case events <- ev:
			case <-ctx.Done():
				return
			}
			switch ev.Type {
			case "added", "joined", "error":
				return
			}
		}
	}()
	var answer <-chan string
	var prompt string
	reply := func(v string) error { return c.action(ctx, "POST", "/answer", &api.Input{Prompt: prompt, Answer: v}) }
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case v, ok := <-answer:
			if !ok {
				return problem("cancel")
			}
			answer = nil
			if err := reply(v); err != nil {
				return err
			}
		case ev, ok := <-events:
			if !ok {
				return problem("service")
			}
			prompt = ev.Prompt
			switch ev.Type {
			case "waiting":
				switch {
				case cmd.name == "add":
					showJoinCommands(os.Stderr, discovery.JoinAddresses(st.Address))
					if c.hasChats {
						fmt.Fprintln(os.Stderr, tr("If the other device already has a device group, use kitehop chat join NAME [address] there.",
							"如果另一台设备已有设备组，请在那台设备运行 kitehop chat join 名称 [地址]。"))
					}
				case pending:
					fmt.Fprintln(os.Stderr, tr("Checking the previous pairing result…", "正在查询上次配对结果…"))
				case cmd.arg != "":
					fmt.Fprintln(os.Stderr, tr("Connecting to the specified address…", "正在连接指定地址…"))
				default:
					fmt.Fprintln(os.Stderr, tr("Looking for the old device…", "正在查找旧设备…"))
				}
			case "network":
				fmt.Fprintln(os.Stderr, pairingHint(cmd, pending))
			case "digits":
				answer = ask(tr("Enter the 6 digits from the new device: ", "请输入新设备上的 6 位数字："), true)
			case "matched":
				if _, err := fmt.Println(tr("Digits match. Confirm on the new device.", "数字一致。请在新设备上确认。")); err != nil {
					return problem("output")
				}
				if err := reply("displayed"); err != nil {
					return err
				}
			case "code":
				fmt.Printf(tr("Pairing code: %s\n", "配对数字：%s\n"), safe(ev.Code))
			case "confirm":
				answer = ask(tr("Does the old device say the digits match? [y/n] ", "旧设备是否显示数字一致？[y/n] "), false)
			case "added":
				fmt.Printf(tr("Connected to %s. If it resets, remove it with %s.\n", "已和%s连接。若新设备重置，请用 %s 移除。\n"), safe(ev.Name), c.invocation("remove"))
				return nil
			case "joined":
				fmt.Printf(tr("Connected to %s.\n", "已和%s连接。\n"), safe(ev.Name))
				if cmd.name == "rejoin" {
					fmt.Fprintf(os.Stderr, tr("Run %s to read the history kept on this computer.\n", "运行 %s 查看仅本机的历史。\n"), c.invocation("log --archived"))
				}
				return nil
			case "error":
				return problem(ev.Error)
			}
		}
	}
}
