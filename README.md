# KiteHop

Send files, text and images between your own devices.

- No account and no server: devices on the same network find each other and connect directly.
- One shared history: whatever you send shows up on all your devices, and a device that was offline catches up when it comes back.
- End-to-end encrypted.

The first version targets Windows, macOS and Linux. iOS, iPadOS and Android are planned.

**Early development.** The command line and desktop interface support text and files. With Go installed, run `go install ./cmd/kitehop` from this checkout on each computer.

## Try the interface from source

Run `npm ci --prefix web` and `npm run build --prefix web` from the project root. Run `kitehop devices` to start the local service.

- In a browser, run `go run ./cmd/kitehop-web`. Open the printed link within one minute. It signs you in once, so keep it private. Press Ctrl+C to close the browser session.
- For a native window, install the Wails v3 platform prerequisites. From `desktop`, run `go run -tags production . -assets ../web/dist`. Closing the window leaves the tray and sync service running. Reopen it from the tray to see the latest messages.

## Connect two computers

1. Run `kitehop add` on the first computer. Keep the window open.
2. Run `kitehop join` on the second computer. If discovery fails, use the full command with the address shown on the first computer.
3. Enter the six digits from the second computer on the first. Only answer `y` on the second computer if the first says the digits match.

Run `kitehop send "Hello"` or `cat log.txt | kitehop`. On the other computer, run `kitehop log` to read the messages. Devices catch up when they reconnect.

Run `kitehop` to see **My devices**. The background service starts when needed. To stop it, run `kitehop stop`.

## Send and save files

1. Run `kitehop send-file photo.jpg` on the sending computer. This shares the file with all your paired devices.
2. On the receiving computer, run `kitehop log` and find the file name. Use the first column as `ID` in the commands below.
3. Files up to 100 MB download automatically while space allows. Run `kitehop fetch ID` for larger files or if the download would take your stored downloads over 20 GB. Keep a device with the file online until the download finishes. Interrupted transfers resume after reconnecting.
4. Run `kitehop save ID photo-copy.jpg` to save a separate copy. Choose a new path. KiteHop won't overwrite an existing file.

## Re-pair a removed computer

Run `kitehop add` on a trusted computer that still has access. On the removed computer, run `kitehop rejoin`, read the prompt and confirm. If discovery fails, use `kitehop rejoin HOST:PORT` with the address shown by `add`. Check the six digits as above.

Until pairing succeeds, this computer keeps its current history. Afterward, use `kitehop log --archived` to read the old history locally. It won't be uploaded. Earlier messages may still arrive from other devices that have copies.

If the result is uncertain, run `kitehop rejoin` without an address to resume. To abandon that attempt, run `kitehop rejoin --abandon`, then check `kitehop devices` on the other computer for an unused entry.

---

KiteHop 用来在你自己的多台设备之间互传文件、文字和图片。不需要账号，也不需要服务器，同一网络内的设备直接连接，共享同一份历史，全程端到端加密。

第一版支持 Windows、macOS 和 Linux，之后会做 iOS、iPadOS 和 Android。

**目前处于早期开发阶段**，命令行和桌面界面已支持文字和文件互传。安装 Go 后，在每台电脑的源码目录运行 `go install ./cmd/kitehop`。

## 从源码试用界面

在项目根目录依次运行 `npm ci --prefix web` 和 `npm run build --prefix web`。用 `kitehop devices` 启动本机服务。

- 浏览器版运行 `go run ./cmd/kitehop-web`，在一分钟内打开终端显示的链接。链接包含一次性登录凭据，请勿分享。按 Ctrl+C 结束网页会话。
- 原生窗口需要安装 Wails v3 对应平台的依赖。进入 `desktop` 目录，运行 `go run -tags production . -assets ../web/dist`。关窗后托盘和同步服务保持运行，从托盘重新打开即可查看最新消息。

## 连接两台电脑

1. 在第一台电脑上运行 `kitehop add`，保持窗口打开。
2. 在第二台电脑上运行 `kitehop join`。如果自动发现失败，改用第一台电脑显示的带地址的完整命令。
3. 把第二台电脑显示的 6 位数字输入第一台电脑。只有第一台电脑显示“数字一致”时，才在第二台电脑上输入 `y`。

运行 `kitehop send "你好"` 或 `cat log.txt | kitehop` 发送文字。在另一台电脑上运行 `kitehop log` 查看消息。离线设备重新连接后会自动补齐消息。

直接运行 `kitehop` 查看**我的设备**。后台服务会按需启动，运行 `kitehop stop` 可停止服务。

## 发送和保存文件

1. 在发送端运行 `kitehop send-file photo.jpg`。文件会分享给所有已配对的设备。
2. 在接收端运行 `kitehop log`，找到文件名。把下面命令中的 `ID` 换成该行第一列的编号。
3. 空间充足时，100 MB 以内的文件会自动下载。文件更大，或下载后本机保存的接收文件将超过 20 GB 时，运行 `kitehop fetch ID` 手动下载。下载期间请保持至少一台有该文件的设备在线，断线后重连会继续下载。
4. 运行 `kitehop save ID photo-copy.jpg` 另存一份。请使用新路径，KiteHop 不会覆盖已有文件。

## 重新配对已被移除的电脑

在一台仍有权限的可信电脑上运行 `kitehop add`。在被移除的电脑上运行 `kitehop rejoin`，阅读提示并确认。如果自动发现失败，用 `add` 显示的地址运行 `kitehop rejoin 地址:端口`。按上面的步骤核对 6 位数字。

配对成功前，本机历史保持原样。成功后，运行 `kitehop log --archived` 查看旧历史。旧历史仅在本机只读保留，不会上传。其他设备已有的消息仍可能同步回来。

如果配对结果待确认，直接运行 `kitehop rejoin` 继续，无需填写地址。要放弃这次配对，运行 `kitehop rejoin --abandon`，然后在另一台电脑上运行 `kitehop devices`，检查是否有多余的设备记录。

## License

[Apache License 2.0](LICENSE)
