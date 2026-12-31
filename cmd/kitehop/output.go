package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/kitehop-app/kitehop/internal/api"
)

var zh bool

func chinese(locale string) bool {
	return strings.HasPrefix(strings.ToLower(locale), "zh")
}
func useChinese() bool {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(key); v != "" {
			return chinese(v)
		}
	}
	return systemChinese()
}
func tr(en, cn string) string {
	if zh {
		return cn
	}
	return en
}

func usage(w io.Writer) {
	fmt.Fprintln(w, tr(`Usage: kitehop                       Show status (or send piped text)
       kitehop add [--history all|new] Connect another device
       kitehop join [HOST[:PORT]]     Connect from the new device
       kitehop rejoin [HOST[:PORT]]   Re-pair this computer after removal
       kitehop rejoin --abandon       Abandon a pending re-pairing
       kitehop send [TEXT]            Send text or read stdin
       kitehop send-file PATH         Send one file
       kitehop fetch ID               Request a download by the ID in log
       kitehop save ID PATH           Save a downloaded file to a new path
       kitehop log [-n COUNT] [-f]    Show history, optionally follow new messages
       kitehop log --full-id          Show all 64 characters of each message ID
       kitehop log --archived         Read old history kept on this computer
       kitehop copy                   Write the latest text to stdout
       kitehop delete ID              Delete by the ID shown in log
       kitehop devices | remove NAME_OR_ID
       kitehop connect HOST[:PORT]    Save a device address
       kitehop chats                  List this computer's device groups and IDs
       kitehop chat create NAME       Create a device group
       kitehop chat join NAME [HOST[:PORT]]
                                      Pair with an existing device group
       kitehop --chat ID [COMMAND]    Select a device group when you have more than one
       kitehop --chat ID chat rename NAME
       kitehop --chat ID chat discard Remove an empty, unpaired device group
       kitehop --chat ID chat leave   Leave and delete the local copy
       kitehop --chat ID chat dissolve
                                      Dissolve the device group for all devices and keep local history
       kitehop run | stop | version`, `用法：kitehop                       查看状态，也可通过管道发送文字
      kitehop add [--history all|new] 连接其他设备
      kitehop join [地址[:端口]]     在新设备上连接
      kitehop rejoin [地址[:端口]]   被移除后重新配对这台电脑
      kitehop rejoin --abandon       放弃待确认的重新配对
      kitehop send [文字]            发送文字，省略时从标准输入读取
      kitehop send-file 路径         发送一个文件
      kitehop fetch 编号             用 log 显示的编号请求下载
      kitehop save 编号 路径         将已下载的文件另存为新文件
      kitehop log [-n 条数] [-f]     查看历史，-f 持续显示新消息
      kitehop log --full-id          显示完整的 64 位消息编号
      kitehop log --archived         查看仅本机的历史（只读）
      kitehop copy                   输出最新一条文字
      kitehop delete 编号            用 log 显示的编号删除消息
      kitehop devices | remove 名称或编号
      kitehop connect 地址[:端口]    保存设备地址
      kitehop chats                  查看本机设备组和编号
      kitehop chat create 名称        创建设备组
      kitehop chat join 名称 [地址[:端口]]
                                     配对加入已有设备组
      kitehop --chat 编号 [命令]      有多个设备组时指定一个
      kitehop --chat 编号 chat rename 名称
      kitehop --chat 编号 chat discard 移除未配对的空设备组
      kitehop --chat 编号 chat leave   退出并删除本机副本
      kitehop --chat 编号 chat dissolve
                                     解散设备组，各设备保留本机只读历史
      kitehop run | stop | version`))
}

// Keep ordinary Unicode readable but never let remote text move the cursor,
// reorder surrounding labels, or create fake log lines.
func safe(text string) string {
	var b strings.Builder
	for _, r := range text {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		q := strconv.QuoteRune(r)
		b.WriteString(q[1 : len(q)-1])
	}
	return b.String()
}
func short(id string) string { return id[:min(12, len(id))] }
func notice(text string) {
	if terminal(os.Stdout) {
		fmt.Println(text)
	}
}
func hint() {
	fmt.Fprintln(os.Stderr, tr("No other device found. Check your firewall and Local Network permission on macOS, or try kitehop connect HOST:PORT.", "还没找到其他设备。请检查防火墙和 macOS 的“本地网络”权限，或试试 kitehop connect 地址:端口。"))
}

func (c *client) status(st api.Status, onlyDevices bool, name string, dissolved bool) {
	if name == "" {
		name = tr("My devices", "我的设备")
	}
	if !st.Grouped {
		fmt.Printf(tr("%s · %s (this device only)\n", "%s · %s（仅本机）\n"), safe(name), safe(st.Name))
		if st.Pending {
			fmt.Fprintf(os.Stderr, tr("Pairing result unknown. Keep the other device online and run %s to check.\n", "配对结果待确认。请保持另一台设备在线，运行 %s 查询。\n"), c.invocation("join"))
		} else if c.explicit {
			fmt.Fprintf(os.Stderr, tr("To connect another device, run %s here. To join an existing device group, run %s here.\n",
				"要连接其他设备，请在本机运行 %s。要加入现有设备组，请运行 %s。\n"), c.invocation("add"), c.invocation("join"))
		} else {
			notice(tr("Run kitehop add on one device and kitehop join on the other.", "在一台电脑运行 kitehop add，在另一台运行 kitehop join。"))
		}
		return
	}
	if !onlyDevices {
		if dissolved {
			name += " · " + localHistoryLabel()
		}
		fmt.Printf("%s · %s\n", safe(name), safe(st.Name))
	}
	for _, d := range st.Devices {
		state := tr("offline", "离线")
		switch {
		case d.Removed:
			state = tr("removed", "已移除")
		case !d.Current:
			state = tr("inactive", "未激活")
		case d.Online:
			state = tr("online", "在线")
		}
		if d.ID == st.ID {
			state += tr(" · this device", " · 本机")
		}
		fmt.Printf("%s  %s  %s\n", short(d.ID), safe(d.Name), state)
	}
	if dissolved {
		return
	}
	if st.Removed {
		fmt.Fprintln(os.Stderr, removedHint(st))
	} else if st.Offline {
		hint()
	}
}

func removedHint(st api.Status) problem {
	if st.RejoinPending {
		return problem("rejoin_pending")
	}
	return problem("removed")
}

type problem string

func (code problem) Error() string {
	var text string
	switch code {
	case "chat_required":
		text = tr("Choose a device group with kitehop --chat ID COMMAND. Run kitehop chats to see the IDs.", "请用 kitehop chats 查看设备组编号，再用 kitehop --chat 编号 命令 指定设备组。")
	case "chat_missing":
		text = tr("Device group not found. Check the ID in kitehop chats.", "找不到此设备组，请用 kitehop chats 核对编号。")
	case "chat_name":
		text = tr("Use a nonempty device group name up to 128 UTF-8 bytes without control characters.", "设备组名称不能为空，最多 128 个 UTF-8 字节，不能包含控制字符。")
	case "chat_default":
		text = tr("You can't leave or dissolve the default device group.", "不能退出或解散默认设备组。")
	case "chat_inactive":
		text = tr("This device group is not paired yet. Finish pairing first, or use chat discard for an empty device group.", "此设备组尚未配对完成。请先完成配对，空设备组可用 chat discard 移除。")
	case "chat_forbidden":
		text = tr("Dissolving a device group requires active membership and a paired route to the other devices.", "需为当前成员，并能通过已配对设备通知其他成员，才可解散设备组。")
	case "chat_changed":
		text = tr("This device group is busy or has changed. Check kitehop chats before trying again.", "此设备组正忙或已发生变化。请用 kitehop chats 核对后再试。")
	case "read_only":
		text = tr("This device group was dissolved. Its history is read-only on this computer.", "此设备组已解散，历史记录仅可在本机查看。")
	case "chat_discard":
		text = tr("Only an empty, unpaired device group without a pending result can be discarded. The default device group stays on this computer.", "只能移除尚未配对且没有待确认结果的空设备组。本机默认设备组会保留。")
	case "chat_join":
		text = tr("Could not pair. Discard the digits. Run kitehop add on the other device, then kitehop chat join NAME [address] here.", "配对未完成，请丢弃本次数字。在另一台设备运行 kitehop add，再在这里运行 kitehop chat join 名称 [地址]。")
	case "duplicate_chat":
		text = tr("This device group is already on this computer. Run kitehop chats to find it.", "本机已有此设备组，请用 kitehop chats 查看。")
	case "ungrouped":
		text = tr("Run kitehop add on one device and kitehop join on the other.", "请在一台电脑运行 kitehop add，在另一台运行 kitehop join。")
	case "grouped":
		text = tr("Already set up. Run kitehop add to connect another device.", "本机已设置。要连接其他设备，请运行 kitehop add。")
	case "removed":
		text = tr("This computer was removed. Run kitehop add on a trusted device that is still connected, then kitehop rejoin here.", "这台电脑已被移除。请在仍有权限的可信设备上运行 kitehop add，再在这里运行 kitehop rejoin。")
	case "rejoin_state":
		text = tr("Only a removed computer can re-pair. Run kitehop to check its current status.", "只有已被移除的电脑才能重新配对。请运行 kitehop 查看当前状态。")
	case "rejoin_peer":
		text = tr("Choose a trusted computer from My devices that still has access. Run kitehop add there, then kitehop rejoin here.", "请在“我的设备”中选择仍有权限的可信电脑，在那边运行 kitehop add，再在这里运行 kitehop rejoin。")
	case "rejoin_pending":
		text = tr("Re-pairing is pending. Your history is unchanged. Run kitehop rejoin without an address to resume or kitehop rejoin --abandon to give up this attempt.", "重新配对待确认，原来的历史不变。请直接运行 kitehop rejoin 继续上次配对，无需填写地址。也可运行 kitehop rejoin --abandon 放弃这次配对。")
	case "rejoin_none":
		text = tr("There is no pending re-pairing to abandon.", "没有待确认的重新配对。")
	case "rejoin_failed":
		text = tr("Re-pairing failed. Discard the digits. Run kitehop add on the trusted device, then kitehop rejoin here.", "重新配对未完成，请丢弃本次数字。在可信设备上重新运行 kitehop add，再在这里运行 kitehop rejoin。")
	case "busy":
		text = tr("Pairing is already in progress. Finish it or press Ctrl+C there first.", "已有配对正在进行，请先完成或在原窗口按 Ctrl+C 取消。")
	case "pending":
		text = tr("Pairing result unknown. Keep the old device online and run kitehop join again to check.", "配对结果待确认。请保持旧设备在线，重新运行 kitehop join 查询结果。")
	case "mismatch":
		text = tr("The digits did not match or pairing stopped. Do not confirm on the new device. Restart with kitehop add.", "数字不一致或配对中断。不要在新设备上确认。请重新运行 kitehop add。")
	case "join":
		text = tr("Connection failed. Discard the digits. Run kitehop add on the old device, then kitehop join [address] here.", "连接未完成，请丢弃本次数字。在旧设备重新运行 kitehop add，再在这里运行 kitehop join [地址]。")
	case "expired":
		text = tr("Pairing expired. Run kitehop add and kitehop join again.", "配对已过期，请重新运行 kitehop add 和 kitehop join。")
	case "membership":
		text = tr("This change is not allowed. Check current members with kitehop devices.", "当前设备无法执行此操作。请用 kitehop devices 检查成员状态。")
	case "device":
		text = tr("Choose another active device by name or ID from kitehop devices.", "请用 kitehop devices 查看设备，选择其他有效设备的名称或编号。")
	case "ambiguous":
		text = tr("More than one match. Use a longer ID.", "匹配到多个结果，请使用更长的编号。")
	case "not_found":
		text = tr("Message not found. Check the ID in kitehop log.", "找不到消息，请用 kitehop log 核对编号。")
	case "file_input":
		text = tr("Choose a readable file up to 1 TiB and wait for edits to finish before sending.", "请选择可读取的文件，大小不超过 1 TiB，等文件写入完成后再发送。")
	case "upload_unknown":
		text = tr("Couldn't confirm the upload. Check kitehop log before sending again.", "无法确认文件是否已发送。请先用 kitehop log 核对记录，以免重复发送。")
	case "file_not_found":
		text = tr("File not found. Check the file ID in kitehop log.", "找不到文件，请用 kitehop log 核对文件编号。")
	case "file_expired":
		text = tr("This device changed. Check kitehop log and try again.", "本机身份已更改，请用 kitehop log 核对后重试。")
	case "file_exists":
		text = tr("The destination already exists. Choose a new path.", "目标已存在，请换一个保存路径。")
	case "file_space":
		text = tr("Free up disk space and try again.", "磁盘空间不足，请腾出空间后重试。")
	case "local_file_missing":
		text = tr("There is no complete copy on this computer. Downloads stopped when the device group was dissolved.", "本机没有此文件的完整副本。设备组已解散，无法再下载。")
	case "unavailable":
		text = tr("File not ready. Run kitehop fetch ID and keep a device with the file online, then try saving again.", "文件尚未就绪。请运行 kitehop fetch 编号，保持有该文件的设备在线，稍后再保存。")
	case "empty":
		text = tr("No text to copy. Send some with kitehop send first.", "没有可复制的文字。请先用 kitehop send 发送文字。")
	case "address":
		text = tr("Enter a host or IP address, optionally with a port, e.g. 192.168.1.5:45873.", "请输入主机名或 IP 地址，可带端口，例如 192.168.1.5:45873。")
	case "name":
		text = tr("Use a nonempty device name up to 255 UTF-8 bytes.", "设备名不能为空，请使用不超过 255 字节的 UTF-8 文字。")
	case "text":
		text = tr("Send nonempty UTF-8 text up to 1 MiB.", "请发送非空的 UTF-8 文字，最大 1 MiB。")
	case "limit":
		text = tr("Device or address limit reached. Check kitehop devices before adding more.", "设备或地址数量已达上限。请先用 kitehop devices 检查设备。")
	case "directory":
		text = tr("Use a private local data folder owned by your user (0700 on Unix). Check KITEHOP_DIR.", "请检查 KITEHOP_DIR，使用当前用户独占的本地目录（Unix 权限 0700）。")
	case "socket":
		text = tr("Can't open the local socket. Use a shorter local path for KITEHOP_DIR.", "无法打开本机套接字。请为 KITEHOP_DIR 选择较短的本地路径。")
	case "keys":
		text = tr("Unlock the system keyring or restore the original keys. Do not delete the data folder.", "请解锁系统凭据库或恢复原有密钥。不要删除数据目录。")
	case "login":
		text = tr("Windows credentials are unavailable in this session (OS 1312). Open PowerShell on the Windows desktop and run KiteHop there. SSH sessions may not have access.", "当前登录会话无法访问 Windows 凭据库（OS 1312）。请在 Windows 桌面打开 PowerShell 运行 KiteHop。SSH 会话可能无法访问凭据库。")
	case "running":
		text = tr("Already running. Run kitehop stop before kitehop run.", "服务已运行。请先运行 kitehop stop，再运行 kitehop run。")
	case "port":
		text = tr("Can't listen. Check KITEHOP_LISTEN or free TCP port 45873.", "无法监听。请检查 KITEHOP_LISTEN 或释放 TCP 端口 45873。")
	case "storage":
		text = tr("Check free disk space, data folder permissions and the system keyring, then retry.", "请检查磁盘空间、数据目录权限和系统凭据库，再重试。")
	case "version":
		text = tr("Service version differs. Run kitehop stop, then kitehop to restart.", "服务与命令行版本不一致。请运行 kitehop stop，再运行 kitehop 重启服务。")
	case "input":
		text = tr("Check the input and try again. See kitehop --help.", "请检查输入后重试。用 kitehop --help 查看用法。")
	case "output":
		text = tr("Can't write output. Check the destination.", "无法写入，请检查输出位置。")
	case "cancel":
		text = tr("Canceled.", "已取消。")
	default:
		text = tr("Can't reach the service. Run kitehop run in a terminal to check startup.", "无法连接后台服务。请在终端运行 kitehop run 查看启动情况。")
	}
	return text
}
