# KiteHop

Send text, photos and files between your own devices.

Only pair devices you own. KiteHop has no user directory, friend requests or account-to-account messaging. A device you pair can receive the content you share with its groups.

- No account or server is required. Devices on the same network connect directly.
- Each device group has its own history. Only devices in that group receive its messages and files, including when they come back online.
- End-to-end encrypted.

The desktop app runs on Windows, macOS and Linux. The iOS, iPadOS and Android samples let you pair devices, create device groups and share text and files while KiteHop is open.

**Early development.** The command line and desktop interface support text and files. With Go installed, run `go install ./cmd/kitehop` from this checkout on each computer.

## Try the interface from source

Run `npm ci --prefix web` and `npm run build --prefix web` from the project root. Run `kitehop devices` to start the local service.

- In a browser, run `go run ./cmd/kitehop-web`. Open the printed link within one minute. It signs you in once, so keep it private. Press Ctrl+C to close the browser session.
- For a native window, install the Wails v3 platform prerequisites. From `desktop`, run `go run -tags production . -assets ../web/dist`. Closing the window leaves the tray and sync service running. Reopen it from the tray to see the latest messages.

### Try a mobile sample

- On macOS, run `mobile/bind.sh ios`, then `cd mobile/ios && xcodegen generate`. Open `KiteHopSample.xcodeproj` in Xcode and select the same development team and App Group for KiteHopSample and KiteHopShare.
- With the Android SDK and NDK installed, run `mobile/bind.sh android`, then `gradle -p mobile/android assembleDebug`. The debug APK is under `mobile/android/build/outputs/apk/debug/`.

Keep KiteHop open on the same network. Run `kitehop add` on the computer, choose the history to share and select the computer on the phone. Compare the digits and send a message from each device to **All devices**.

On iPhone and iPad, open KiteHop once to load your device groups. In another app, share one item and choose KiteHop or a suggested device group. Confirm the destination, then open KiteHop to send. iOS decides which groups appear in the suggestions row. If the group or its members change before delivery, KiteHop will not send the item.

## Connect two computers

1. Run `kitehop add` on the first computer. Choose whether to share available history and keep the window open.
2. Run `kitehop join` on the second computer. If discovery fails, use the full command with the address shown on the first computer.
3. Enter the six digits from the second computer on the first. Only answer `y` on the second computer if the first says the digits match.

Run `kitehop send "Hello"` or `cat log.txt | kitehop`. On the other computer, run `kitehop log` to read the messages. Devices catch up when they reconnect.

Run `kitehop` to see **My devices**. The background service starts when needed. To stop it, run `kitehop stop`.

## Choose which devices receive your messages

Every paired device joins **All devices**. At each pairing you choose whether to share the history available to the inviting device or just new messages. For new messages only, update KiteHop on every device first. An offline device starts sharing with the newcomer once it learns about the pairing. Scripts can use `kitehop add --history all` or `kitehop add --history new`.

To share only selected files with a work computer, open **Messages**, click **+**, then choose **New device group**. Pick a name, icon and the devices to invite. You can start with just this device. Offline devices join when they reconnect. Invitees can read existing messages and files in that group.

On the command line, use `kitehop chat create Work` and `kitehop chats` to find its local ID. Run `kitehop --chat ID add` there and `kitehop chat join Work` on the other computer. With multiple device groups, put `--chat ID` before commands such as `send`, `log`, `devices` and `rejoin`. IDs are local to each computer.

To manage a device group created by invitation, open its member list or use the commands below. Update each device first. **All devices** is protected.

- **Leave and delete** (`kitehop --chat ID chat leave`) permanently removes the copy on this device. Other devices can keep using the group.
- **Dissolve device group** (`kitehop --chat ID chat dissolve`) requires confirmation. Any active member can do it. Each device stops syncing when it receives the notice and keeps its local history and downloaded files read-only. Devices paired directly with `chat join` alone have no invitation channel for these notices.

On desktop, right-click a dissolved device group or click **…**. Choose **Move to local archive** to take it off the Messages list and keep its read-only history. In **Local archive**, choose **Move back to Messages** to put it back. **Delete from this computer** asks for confirmation and permanently removes the local history and attachments. Other devices and separately saved files are unaffected.

Use the copy button below a message to copy its Markdown and LaTeX, or select a passage and copy it separately. Use `$x^2$` for inline math and `$$x^2$$` for a separate equation. Code blocks stay literal. The app displays the original source for unsupported formulas and oversized messages.

Click an HTTP or HTTPS link to open a tab alongside your photos and files. On Mac and Windows, browse in the preview pane, expand it, or return to your messages without losing your place. Select **Open in browser** for downloads, sites that require your browser, or when using Linux or the web client.

Open **Settings** for language and notification previews. Use search to filter by files, photos and videos, links, music or date. On desktop, select a downloaded file to preview it. Open more files in separate tabs and switch between them. Office previews focus on text and tables. Media playback depends on the system.

## Copy on one computer, paste on another

In the desktop app, turn on **Settings → Clipboard relay** on each computer you want to use. It's off by default. Copy text or an image, then paste as usual (⌘V on Mac or Ctrl+V on Windows and Linux). You can paste it again until the next copy replaces it. The tray keeps relay running when you close the window.

On mobile, relay only runs while KiteHop is active in the foreground. The system may ask for clipboard access.

**All directly connected devices with relay on share new copies immediately**, including passwords and verification codes, regardless of which device group is open. KiteHop keeps no clipboard history and never sends earlier copies when you enable relay or reconnect. Your own clipboard manager may keep a separate history. Relay supports up to 1 MiB of text or a 4 MiB PNG. On Wayland, background clipboard access depends on the desktop environment.

## Take a screenshot

Press **⌘⇧X** on Mac or **Ctrl+Shift+X** on Windows to take a screenshot. The global shortcut is on by default while KiteHop is running. Turn it off in **Settings → Screenshot** to use it only in the app. If KiteHop is locked, unlock it and press the shortcut again.

In the desktop app, click the **scissors** beside the message box to take a screenshot without KiteHop. To keep the app in the picture, click the arrow next to the scissors and choose **Include KiteHop this time**. Click a detected window or drag to select an area. Drag a rectangle or ellipse by its outline with the matching tool to move it. Click the outline to show resize handles and a rotation handle. Drag a line or arrow by its stroke or adjust either endpoint. Hold Shift while resizing a corner to keep proportions, or while rotating for 15° steps. Copy, save or choose **Add to message**. Check the device group and click **Send** when ready. Press Escape to cancel.

On macOS, click **Open System Settings** when prompted. Turn on KiteHop under **Screen & System Audio Recording**, then return to KiteHop and click **Continue screenshot**. If macOS asks you to quit and reopen the app, start a new screenshot after reopening. Exit full screen first on macOS and Linux. Window detection depends on the desktop environment. Wayland requires a compatible compositor and `grim` and only offers area selection.

## Send and save files

On desktop, select several files with the paperclip, drop them into the conversation, or paste them. Remove any you don’t want, then click Send once. Each file is sent as a separate message, in order. The caption goes with the first file. If an upload stops, check the last message before sending the remaining files.

1. Run `kitehop send-file photo.jpg` on the sending computer. This shares the file with the devices in the selected device group.
2. On the receiving computer, run `kitehop log` and find the file name. Use the first column as `ID` in the commands below.
3. Files up to 100 MB download automatically while space allows. Run `kitehop fetch ID` for larger files or if the download would take your stored downloads over 20 GB. Keep a device with the file online until the download finishes. Interrupted transfers resume after reconnecting.
4. Run `kitehop save ID photo-copy.jpg` to save a separate copy. Choose a new path. KiteHop won't overwrite an existing file.

## Re-pair a removed computer

Run `kitehop add` on a trusted computer that still has access. On the removed computer, run `kitehop rejoin`, read the prompt and confirm. If discovery fails, use `kitehop rejoin HOST:PORT` with the address shown by `add`. Check the six digits as above.

Until pairing succeeds, this computer keeps its current history. Afterward, use `kitehop log --archived` to read the old history locally. It won't be uploaded. Earlier messages may still arrive from other devices that have copies.

If the result is uncertain, run `kitehop rejoin` without an address to resume. To abandon that attempt, run `kitehop rejoin --abandon`, then check `kitehop devices` on the other computer for an unused entry.

---

在你自己的设备之间传文字、图片和文件。

请只配对自己的设备。KiteHop 不提供用户搜索、添加好友或通过账号与他人聊天的功能。配对后，设备可以接收你发到相应设备组的内容。

同一网络内的设备直接连接，无需账号或服务器，传输全程端到端加密。每个设备组单独保存历史记录。

桌面应用支持 Windows、macOS 和 Linux。iOS、iPadOS 和 Android 样例可以配对、创建设备组和收发文字与文件，请在同步期间保持应用在前台。

**目前处于早期开发阶段**，命令行和桌面界面已支持文字和文件互传。安装 Go 后，在每台电脑的源码目录运行 `go install ./cmd/kitehop`。

## 从源码试用界面

在项目根目录依次运行 `npm ci --prefix web` 和 `npm run build --prefix web`。用 `kitehop devices` 启动本机服务。

- 浏览器版运行 `go run ./cmd/kitehop-web`，在一分钟内打开终端显示的链接。链接包含一次性登录凭据，请勿分享。按 Ctrl+C 结束网页会话。
- 原生窗口需要安装 Wails v3 对应平台的依赖。进入 `desktop` 目录，运行 `go run -tags production . -assets ../web/dist`。关窗后托盘和同步服务保持运行，从托盘重新打开即可查看最新消息。

### 试用手机样例

- iOS 和 iPadOS 在 Mac 上先运行 `mobile/bind.sh ios`，再运行 `cd mobile/ios && xcodegen generate`。用 Xcode 打开 `KiteHopSample.xcodeproj`，为 KiteHopSample 和 KiteHopShare 选择相同的开发团队和 App Group 后在真机运行。
- Android 需要 SDK 和 NDK。先运行 `mobile/bind.sh android`，再运行 `gradle -p mobile/android assembleDebug`。调试 APK 在 `mobile/android/build/outputs/apk/debug/`。

手机和电脑连接同一网络，让 KiteHop 保持在前台。在电脑上运行 `kitehop add`，选择是否同步历史。手机上选择这台电脑，核对配对数字后，在「所有设备」互发一条消息。

在 iPhone 或 iPad 上先打开一次 KiteHop 加载设备组。在其他应用里分享一项内容，选择 KiteHop 或系统建议的设备组，确认目标后打开 KiteHop 发送。分享面板第一排显示哪些设备组由系统决定。如果发送前设备组或成员发生变化，KiteHop 会停止发送。

## 连接两台电脑

1. 在第一台电脑上运行 `kitehop add`，选择是否同步历史，保持窗口打开。
2. 在第二台电脑上运行 `kitehop join`。如果自动发现失败，改用第一台电脑显示的带地址的完整命令。
3. 把第二台电脑显示的 6 位数字输入第一台电脑。只有第一台电脑显示“数字一致”时，才在第二台电脑上输入 `y`。

运行 `kitehop send "你好"` 或 `cat log.txt | kitehop` 发送文字。在另一台电脑上运行 `kitehop log` 查看消息。离线设备重新连接后会自动补齐消息。

直接运行 `kitehop` 查看**我的设备**。后台服务会按需启动，运行 `kitehop stop` 可停止服务。

## 选择接收消息的设备

新配对的设备会加入**所有设备**。每次配对时，可以同步邀请设备有权查看的历史，也可以只同步新消息。若选择后者，请先更新所有设备上的 KiteHop。离线设备得知这次配对后，新发的消息才会同步给新设备。脚本可以用 `kitehop add --history all` 或 `kitehop add --history new` 明确选择。

如需单独给工作电脑发文件，在**消息**页点 **＋** 创建设备组，选择图标、填写名称并勾选要邀请的设备。可以先只选本机，离线设备重连后会加入。受邀设备可以查看组内已有的消息和文件。

命令行可用 `kitehop chat create 工作` 创建设备组，再用 `kitehop chats` 查看本机的设备组编号。在这台电脑上运行 `kitehop --chat 编号 add`，另一台运行 `kitehop chat join 工作`。有多个设备组时，在 `send`、`log`、`devices`、`rejoin` 等命令前加 `--chat 编号`，编号以当前电脑显示的为准。

点设备组名称即可管理组内设备，也可以用下面的命令。请先更新所有设备。默认的**所有设备**不能退出或解散。

- **退出并删除**（`kitehop --chat 编号 chat leave`）永久删除此设备组在本机的副本，其他设备仍能使用。
- **解散设备组**（`kitehop --chat 编号 chat dissolve`）需要再次确认。任一有效成员都能解散。各设备收到通知后停止同步，已收到的历史和下载完整的文件保留在本机，只能查看和另存。仅用 `chat join` 单独配对的设备没有接收这类通知的邀请通道。

在电脑上，右键点击已解散的设备组，或点这一行的 **…**。选择**移至本机存档**，设备组会从消息列表移除，历史仍可只读查看。在**本机存档**中可以将它**放回消息列表**。选择**从本机删除**并确认后，这台电脑上的消息记录和附件将永久删除。其他设备和已另存的文件不受影响。

点消息下方的复制图标可复制含 Markdown 和 LaTeX 的原文，也可以直接选中一段文字复制。行内公式写作 `$x^2$`，独立公式写作 `$$x^2$$`。代码块保留原样。遇到不支持的公式或过长的消息，应用会显示原文。

点击消息里的 HTTP 或 HTTPS 链接，网页会和图片、文件排在同一行预览页签里。在 Mac 和 Windows 上可以在浏览网页的同时收发消息、展开预览，或在不同页签之间切换。如需下载、网站要求使用系统浏览器，或在 Linux 和网页版中查看网页，点击「在浏览器中打开」。

在**设置**里选择语言和通知预览。搜索时可按文件、图片与视频、链接、音乐或日期筛选。桌面端点击已下载的文件即可预览。可以打开多个文件，点击页签切换。Office 文档主要显示文字和表格，音视频播放能力取决于系统。

## 在一台电脑复制，在另一台粘贴

在需要接力的每台电脑上，打开桌面版的**设置 → 剪贴板接力**。默认关闭。复制文字或图片后，在另一台电脑上直接按 ⌘V（Mac）或 Ctrl+V（Windows 和 Linux）。可以重复粘贴，直到下一次复制覆盖。关掉窗口后，只要托盘还在，接力就会继续。

手机和平板上的接力只在 KiteHop 位于前台时工作。系统可能会询问是否允许访问剪贴板。

**所有已开启接力且直接连接的设备都会立即同步新复制的内容**，包括密码和验证码，不受当前设备组限制。KiteHop 不保存剪贴板历史，开启或重连时不补发之前的内容。系统或其他剪贴板工具可能另有历史记录。接力支持最多 1 MiB 的文字或 4 MiB 的 PNG 图片。Wayland 下能否在后台接力取决于桌面环境。

## 截图和标注

在 Mac 上按 **⌘⇧X**，在 Windows 上按 **Ctrl+Shift+X** 即可截图。KiteHop 运行时默认在全局生效。关闭「设置 → 截图 → 全局截图快捷键」后，只在应用内生效。应用已锁定时，先解锁，再按一次快捷键。

点桌面应用输入框旁的**剪刀**，默认截图不包含 KiteHop。想把应用一起截进去，点剪刀旁的箭头，选择**本次包含 KiteHop**。单击识别出的窗口，或拖动框选区域。选择对应的绘图工具，拖动矩形或椭圆的边缘即可移动，点击边缘会显示缩放点和旋转柄。直线和箭头可以拖动线身或调整端点。按住 Shift 拖角点可等比缩放，按住 Shift 旋转时每次转 15°。编辑后可以复制、另存或**添加到消息**。确认当前设备组后再点**发送**。按 Esc 取消。

在 Mac 上，按提示点**打开系统设置**，在「录屏与系统录音」里打开 KiteHop 旁的开关，返回应用后点**继续截图**。如果系统要求退出并重新打开应用，重开后再点一次剪刀。在 macOS 和 Linux 上请先退出全屏。能否识别窗口取决于桌面环境。Wayland 需要兼容的合成器和 `grim`，仅支持框选。

## 发送和保存文件

桌面端可以点回形针多选文件，也可以拖入或粘贴多个文件。发送前可以逐个移除。点一次发送，每个文件会按顺序单独发出，说明附在第一个文件上。上传中断后，先核对最后一条消息，再发送剩余文件。

1. 在发送端运行 `kitehop send-file photo.jpg`。文件会分享给当前设备组里的设备。
2. 在接收端运行 `kitehop log`，找到文件名。把下面命令中的 `ID` 换成该行第一列的编号。
3. 空间充足时，100 MB 以内的文件会自动下载。文件更大，或下载后本机保存的接收文件将超过 20 GB 时，运行 `kitehop fetch ID` 手动下载。下载期间请保持至少一台有该文件的设备在线，断线后重连会继续下载。
4. 运行 `kitehop save ID photo-copy.jpg` 另存一份。请使用新路径，KiteHop 不会覆盖已有文件。

## 重新配对已被移除的电脑

在一台仍有权限的可信电脑上运行 `kitehop add`。在被移除的电脑上运行 `kitehop rejoin`，阅读提示并确认。如果自动发现失败，用 `add` 显示的地址运行 `kitehop rejoin 地址:端口`。按上面的步骤核对 6 位数字。

配对成功前，本机历史保持原样。成功后，运行 `kitehop log --archived` 查看旧历史。旧历史仅在本机只读保留，不会上传。其他设备已有的消息仍可能同步回来。

如果配对结果待确认，直接运行 `kitehop rejoin` 继续，无需填写地址。要放弃这次配对，运行 `kitehop rejoin --abandon`，然后在另一台电脑上运行 `kitehop devices`，检查是否有多余的设备记录。

## License

[Apache License 2.0](LICENSE)
