# KiteHop

Send files, text and images between your own devices.

- No account and no server: devices on the same network find each other and connect directly.
- One shared history: whatever you send shows up on all your devices, and a device that was offline catches up when it comes back.
- End-to-end encrypted.

The first version targets Windows, macOS and Linux. iOS, iPadOS and Android are planned.

**Early development.** The command line currently supports text. With Go installed, run `go install ./cmd/kitehop` from this checkout on each computer.

## Connect two computers

1. Run `kitehop add` on the first computer. Keep the window open.
2. Run `kitehop join` on the second computer. If discovery fails, use the full command with the address shown on the first computer.
3. Enter the six digits from the second computer on the first. Only answer `y` on the second computer if the first says the digits match.

Run `kitehop send "Hello"` or `cat log.txt | kitehop`. On the other computer, run `kitehop log` to read the messages. Devices catch up when they reconnect.

Run `kitehop` to see **My devices**. The background service starts when needed. To stop it, run `kitehop stop`.

## Re-pair a removed computer

Run `kitehop add` on a trusted computer that still has access. On the removed computer, run `kitehop rejoin`, read the prompt and confirm. If discovery fails, use `kitehop rejoin HOST:PORT` with the address shown by `add`. Check the six digits as above.

Until pairing succeeds, this computer keeps its current history. Afterward, use `kitehop log --archived` to read the old history locally. It won't be uploaded. Earlier messages may still arrive from other devices that have copies.

If the result is uncertain, run `kitehop rejoin` without an address to resume. To abandon that attempt, run `kitehop rejoin --abandon`, then check `kitehop devices` on the other computer for an unused entry.

---

KiteHop 用来在你自己的多台设备之间互传文件、文字和图片。不需要账号，也不需要服务器，同一网络内的设备直接连接，共享同一份历史，全程端到端加密。

第一版支持 Windows、macOS 和 Linux，之后会做 iOS、iPadOS 和 Android。

**目前处于早期开发阶段**，命令行已支持文字互传。安装 Go 后，在每台电脑的源码目录运行 `go install ./cmd/kitehop`。

## 连接两台电脑

1. 在第一台电脑上运行 `kitehop add`，保持窗口打开。
2. 在第二台电脑上运行 `kitehop join`。如果自动发现失败，改用第一台电脑显示的带地址的完整命令。
3. 把第二台电脑显示的 6 位数字输入第一台电脑。只有第一台电脑显示“数字一致”时，才在第二台电脑上输入 `y`。

运行 `kitehop send "你好"` 或 `cat log.txt | kitehop` 发送文字。在另一台电脑上运行 `kitehop log` 查看消息。离线设备重新连接后会自动补齐消息。

直接运行 `kitehop` 查看**我的设备**。后台服务会按需启动，运行 `kitehop stop` 可停止服务。

## 重新配对已被移除的电脑

在一台仍有权限的可信电脑上运行 `kitehop add`。在被移除的电脑上运行 `kitehop rejoin`，阅读提示并确认。如果自动发现失败，用 `add` 显示的地址运行 `kitehop rejoin 地址:端口`。按上面的步骤核对 6 位数字。

配对成功前，本机历史保持原样。成功后，运行 `kitehop log --archived` 查看旧历史。旧历史仅在本机只读保留，不会上传。其他设备已有的消息仍可能同步回来。

如果配对结果待确认，直接运行 `kitehop rejoin` 继续，无需填写地址。要放弃这次配对，运行 `kitehop rejoin --abandon`，然后在另一台电脑上运行 `kitehop devices`，检查是否有多余的设备记录。

## License

[Apache License 2.0](LICENSE)
