# KiteHop

Send files, text and images between your own devices.

- No account and no server: devices on the same network find each other and connect directly.
- One shared history: whatever you send shows up on all your devices, and a device that was offline catches up when it comes back.
- End-to-end encrypted.

The first version targets Windows, macOS and Linux. iOS, iPadOS and Android are planned.

**Early development.** The command line and desktop interface currently support text. With Go installed, run `go install ./cmd/kitehop` from this checkout on each computer.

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

---

KiteHop 用来在你自己的多台设备之间互传文件、文字和图片。不需要账号，也不需要服务器，同一网络内的设备直接连接，共享同一份历史，全程端到端加密。

第一版支持 Windows、macOS 和 Linux，之后会做 iOS、iPadOS 和 Android。

**目前处于早期开发阶段**，命令行和桌面界面已支持文字互传。安装 Go 后，在每台电脑的源码目录运行 `go install ./cmd/kitehop`。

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

## License

[Apache License 2.0](LICENSE)
