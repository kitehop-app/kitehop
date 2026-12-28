# KiteHop

Send files, text and images between your own devices.

- No account and no server: devices on the same network find each other and connect directly.
- Each chat has its own history. Only devices in that chat receive its messages and files, including when they come back online.
- End-to-end encrypted.

The desktop app runs on Windows, macOS and Linux. The iOS, iPadOS and Android samples support pairing and a text sync check.

**Early development.** The command line and desktop interface support text and files. With Go installed, run `go install ./cmd/kitehop` from this checkout on each computer.

## Try the interface from source

Run `npm ci --prefix web` and `npm run build --prefix web` from the project root. Run `kitehop devices` to start the local service.

- In a browser, run `go run ./cmd/kitehop-web`. Open the printed link within one minute. It signs you in once, so keep it private. Press Ctrl+C to close the browser session.
- For a native window, install the Wails v3 platform prerequisites. From `desktop`, run `go run -tags production . -assets ../web/dist`. Closing the window leaves the tray and sync service running. Reopen it from the tray to see the latest messages.

### Try a mobile sample

- On macOS, run `mobile/bind.sh ios`, then `cd mobile/ios && xcodegen generate`. Open `KiteHopSample.xcodeproj` in Xcode and select a development team to run on an iPhone or iPad.
- With the Android SDK and NDK installed, run `mobile/bind.sh android`, then `gradle -p mobile/android assembleDebug`. The debug APK is under `mobile/android/build/outputs/apk/debug/`.

Keep the sample open on the same network. Run `kitehop add` on a test computer, choose its address on the phone and compare the digits. On the computer, run `kitehop send "Phone check"` and then `kitehop log --full-id -n 1`. Compare the full 64-character ID in the first column and the message text with the phone. Use the sample to reopen the database and verify the same message again.

## Connect two computers

1. Run `kitehop add` on the first computer. Keep the window open.
2. Run `kitehop join` on the second computer. If discovery fails, use the full command with the address shown on the first computer.
3. Enter the six digits from the second computer on the first. Only answer `y` on the second computer if the first says the digits match.

Run `kitehop send "Hello"` or `cat log.txt | kitehop`. On the other computer, run `kitehop log` to read the messages. Devices catch up when they reconnect.

Run `kitehop` to see **My devices**. The background service starts when needed. To stop it, run `kitehop stop`.

## Keep chats separate

You can keep using **My devices** for everything. To share only selected files with a work computer, click the chat name at the top of Messages and choose **New chat**. Name it, then select **Add a device** there. On the work computer, use **Join a chat** and check the digits. You can give the same chat a different name on each computer.

On the command line, use `kitehop chat create Work` and `kitehop chats` to find its local ID. Run `kitehop --chat ID add` there and `kitehop chat join Work` on the other computer. With multiple chats, put `--chat ID` before commands such as `send`, `log`, `devices` and `rejoin`. IDs are local to each computer.

Open **Settings** for language and notification previews. Select a downloaded file in Messages or Files to open a preview. In a wide window, the conversation stays on the left while you preview files on the right. Click another file to open it in a new tab. In a narrow window, use the Messages or Files tab to return to the list. Office previews focus on text and tables. Media playback depends on the system.

## Copy on one computer, paste on another

In the desktop app, turn on **Settings → Clipboard relay** on each computer you want to use. It's off by default. Copy text or an image, then paste as usual (⌘V on Mac or Ctrl+V on Windows and Linux). You can paste it again until the next copy replaces it. The tray keeps relay running when you close the window.

**All directly connected computers with relay on share new copies immediately**, including passwords and verification codes, regardless of which chat is open. KiteHop keeps no clipboard history and never sends earlier copies when you enable relay or reconnect. Your own clipboard manager may keep a separate history. Relay supports up to 1 MiB of text or a 4 MiB PNG. On Wayland, background clipboard access depends on the desktop environment.

## Take a screenshot

In the desktop app, click the **scissors** beside the message box to take a screenshot without KiteHop. To keep the app in the picture, click the arrow next to the scissors and choose **Include KiteHop this time**. Click a detected window or drag to select an area. Draw, add text or change colors, then copy, save or choose **Add to message**. Check the chat and click **Send** when ready. Press Escape to cancel.

On macOS, click **Open System Settings** when prompted. Turn on KiteHop under **Screen & System Audio Recording**, then return to KiteHop and click **Continue screenshot**. If macOS asks you to quit and reopen the app, start a new screenshot after reopening. Exit full screen first on macOS and Linux. Window detection depends on the desktop environment. Wayland requires a compatible compositor and `grim` and only offers area selection.

## Send and save files

1. Run `kitehop send-file photo.jpg` on the sending computer. This shares the file with the devices in the selected chat.
2. On the receiving computer, run `kitehop log` and find the file name. Use the first column as `ID` in the commands below.
3. Files up to 100 MB download automatically while space allows. Run `kitehop fetch ID` for larger files or if the download would take your stored downloads over 20 GB. Keep a device with the file online until the download finishes. Interrupted transfers resume after reconnecting.
4. Run `kitehop save ID photo-copy.jpg` to save a separate copy. Choose a new path. KiteHop won't overwrite an existing file.

## Re-pair a removed computer

Run `kitehop add` on a trusted computer that still has access. On the removed computer, run `kitehop rejoin`, read the prompt and confirm. If discovery fails, use `kitehop rejoin HOST:PORT` with the address shown by `add`. Check the six digits as above.

Until pairing succeeds, this computer keeps its current history. Afterward, use `kitehop log --archived` to read the old history locally. It won't be uploaded. Earlier messages may still arrive from other devices that have copies.

If the result is uncertain, run `kitehop rejoin` without an address to resume. To abandon that attempt, run `kitehop rejoin --abandon`, then check `kitehop devices` on the other computer for an unused entry.

---

KiteHop 用来在你自己的多台设备之间互传文件、文字和图片。不需要账号，也不需要服务器，同一网络内的设备直接连接，全程端到端加密。每个聊天单独保存历史，只有加入这个聊天的设备会收到其中的消息和文件。

桌面应用支持 Windows、macOS 和 Linux。iOS、iPadOS 和 Android 提供配对和文字同步验证样例。

**目前处于早期开发阶段**，命令行和桌面界面已支持文字和文件互传。安装 Go 后，在每台电脑的源码目录运行 `go install ./cmd/kitehop`。

## 从源码试用界面

在项目根目录依次运行 `npm ci --prefix web` 和 `npm run build --prefix web`。用 `kitehop devices` 启动本机服务。

- 浏览器版运行 `go run ./cmd/kitehop-web`，在一分钟内打开终端显示的链接。链接包含一次性登录凭据，请勿分享。按 Ctrl+C 结束网页会话。
- 原生窗口需要安装 Wails v3 对应平台的依赖。进入 `desktop` 目录，运行 `go run -tags production . -assets ../web/dist`。关窗后托盘和同步服务保持运行，从托盘重新打开即可查看最新消息。

### 试用手机样例

- iOS 和 iPadOS 在 Mac 上先运行 `mobile/bind.sh ios`，再运行 `cd mobile/ios && xcodegen generate`。用 Xcode 打开 `KiteHopSample.xcodeproj`，选择开发团队后在真机运行。
- Android 需要 SDK 和 NDK。先运行 `mobile/bind.sh android`，再运行 `gradle -p mobile/android assembleDebug`。调试 APK 在 `mobile/android/build/outputs/apk/debug/`。

手机和电脑连接同一网络，让样例保持在前台。在测试电脑上运行 `kitehop add`，手机选择电脑地址，核对配对数字。在电脑上运行 `kitehop send "手机测试"`，再运行 `kitehop log --full-id -n 1`。将第一列完整的 64 位消息编号和正文与手机上的消息核对，再用样例重开本机数据库，确认同一条消息仍然一致。

## 连接两台电脑

1. 在第一台电脑上运行 `kitehop add`，保持窗口打开。
2. 在第二台电脑上运行 `kitehop join`。如果自动发现失败，改用第一台电脑显示的带地址的完整命令。
3. 把第二台电脑显示的 6 位数字输入第一台电脑。只有第一台电脑显示“数字一致”时，才在第二台电脑上输入 `y`。

运行 `kitehop send "你好"` 或 `cat log.txt | kitehop` 发送文字。在另一台电脑上运行 `kitehop log` 查看消息。离线设备重新连接后会自动补齐消息。

直接运行 `kitehop` 查看**我的设备**。后台服务会按需启动，运行 `kitehop stop` 可停止服务。

## 分开使用不同的聊天

平常用**我的设备**就可以。如果只想给工作电脑发部分文件，点消息列表顶部的聊天名称，选择**新建聊天**，命名后在这里点**添加设备**。工作电脑选择**加入聊天**，按提示核对数字。每台电脑可以为同一个聊天取不同的名字。

命令行可用 `kitehop chat create 工作` 创建聊天，再用 `kitehop chats` 查看本机的聊天编号。在这台电脑上运行 `kitehop --chat 编号 add`，另一台运行 `kitehop chat join 工作`。有多个聊天时，在 `send`、`log`、`devices`、`rejoin` 等命令前加 `--chat 编号`，编号以当前电脑显示的为准。

在**设置**里选择语言和通知预览。点消息或文件列表中已下载的文件即可预览。窗口较宽时，左边保留聊天，右边显示预览。点其他文件可在新页签打开。窗口较窄时，点「消息」或「文件」页签返回列表。Office 文档主要显示文字和表格，音视频播放能力取决于系统。

## 在一台电脑复制，在另一台粘贴

在需要接力的每台电脑上，打开桌面版的**设置 → 剪贴板接力**。默认关闭。复制文字或图片后，在另一台电脑上直接按 ⌘V（Mac）或 Ctrl+V（Windows 和 Linux）。可以重复粘贴，直到下一次复制覆盖。关掉窗口后，只要托盘还在，接力就会继续。

**所有已开启接力且直接连接的电脑都会立即同步新复制的内容**，包括密码和验证码，不受当前聊天限制。KiteHop 不保存剪贴板历史，开启或重连时不补发之前的内容。系统或其他剪贴板工具可能另有历史记录。接力支持最多 1 MiB 的文字或 4 MiB 的 PNG 图片。Wayland 下能否在后台接力取决于桌面环境。

## 截图和标注

点桌面应用输入框旁的**剪刀**，默认截图不包含 KiteHop。想把应用一起截进去，点剪刀旁的箭头，选择**本次包含 KiteHop**。单击识别出的窗口，或拖动框选区域。画线、加文字或形状、选颜色后，可以复制、另存或**添加到消息**。确认当前聊天后再点**发送**。按 Esc 取消。

在 Mac 上，按提示点**打开系统设置**，在「录屏与系统录音」里打开 KiteHop 旁的开关，返回应用后点**继续截图**。如果系统要求退出并重新打开应用，重开后再点一次剪刀。在 macOS 和 Linux 上请先退出全屏。能否识别窗口取决于桌面环境。Wayland 需要兼容的合成器和 `grim`，仅支持框选。

## 发送和保存文件

1. 在发送端运行 `kitehop send-file photo.jpg`。文件会分享给当前聊天里的设备。
2. 在接收端运行 `kitehop log`，找到文件名。把下面命令中的 `ID` 换成该行第一列的编号。
3. 空间充足时，100 MB 以内的文件会自动下载。文件更大，或下载后本机保存的接收文件将超过 20 GB 时，运行 `kitehop fetch ID` 手动下载。下载期间请保持至少一台有该文件的设备在线，断线后重连会继续下载。
4. 运行 `kitehop save ID photo-copy.jpg` 另存一份。请使用新路径，KiteHop 不会覆盖已有文件。

## 重新配对已被移除的电脑

在一台仍有权限的可信电脑上运行 `kitehop add`。在被移除的电脑上运行 `kitehop rejoin`，阅读提示并确认。如果自动发现失败，用 `add` 显示的地址运行 `kitehop rejoin 地址:端口`。按上面的步骤核对 6 位数字。

配对成功前，本机历史保持原样。成功后，运行 `kitehop log --archived` 查看旧历史。旧历史仅在本机只读保留，不会上传。其他设备已有的消息仍可能同步回来。

如果配对结果待确认，直接运行 `kitehop rejoin` 继续，无需填写地址。要放弃这次配对，运行 `kitehop rejoin --abandon`，然后在另一台电脑上运行 `kitehop devices`，检查是否有多余的设备记录。

## License

[Apache License 2.0](LICENSE)
