import SwiftUI

struct SettingsPage: View {
    @EnvironmentObject private var model: SampleModel
    @EnvironmentObject private var appLock: AppLock
    @AppStorage("appearance") private var appearance = "system"
    @AppStorage(ScenePrivacyCover.preference) private var privacyCover = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.openURL) private var openURL
    @Environment(\.dynamicTypeSize) private var typeSize
    @ScaledMetric(relativeTo: .body) private var iconWidth = PanelLabelStyle.standardWidth
    private var labels: PanelLabelStyle { PanelLabelStyle(iconWidth: iconWidth) }
    @State private var jumping = false
    @State private var askRelay = false
    @State private var pasteResult: PasteRequestResult?
    let directory: ChatDirectory

    private let pasteNotice = String(localized: "Requesting access tries to read the current clipboard text once. This check won’t send or save it.")

    var body: some View {
        PaddedPage {
            PageHeader(title: "Settings") {}
            VStack(alignment: .leading, spacing: 6) {
                let wordmark = Image("KiteWordmark").resizable().scaledToFit().frame(width: 160)
                    .frame(minHeight: 44).contentShape(Rectangle()).accessibilityLabel("KiteHop")
                if reduceMotion {
                    wordmark
                } else {
                    Button {
                        guard !jumping else { return }
                        withAnimation(.easeOut(duration: 0.18)) { jumping = true }
                        DispatchQueue.main.asyncAfter(deadline: .now() + 0.18) {
                            withAnimation(.spring(response: 0.35, dampingFraction: 0.58)) { jumping = false }
                        }
                    } label: {
                        wordmark.offset(y: jumping ? -10 : 0)
                    }.buttonStyle(.plain).accessibilityHint("Hop")
                }
                Text(verbatim: directory.local?.title ?? model.deviceName).font(.footnote).foregroundStyle(Color.muted)
            }.padding(.vertical, 9)
            Panel(title: "General") {
                if let preference = directory.status.preferences?.presentation {
                    pickerRow("In-app previews", icon: "bell") {
                        Picker("In-app previews", selection: Binding(get: { preference }, set: { newValue in
                            model.submit(.api(directory.primary.path + "/preferences", ChatInput(preview: newValue)),
                                         returning: DeviceStatus.Preferences.self) { _ in }
                        })) {
                            Text("Hide content").tag("private")
                            Text("Source only").tag("source")
                            Text("Full content").tag("full")
                        }.labelsHidden().disabled(model.busy)
                    }
                    Divider().padding(.leading, labels.textInset)
                }
                pickerRow("Appearance", icon: "circle.lefthalf.filled") {
                    Picker("Appearance", selection: $appearance) {
                        Text("System").tag("system")
                        Text("Light").tag("light")
                        Text("Dark").tag("dark")
                    }.labelsHidden()
                }
            }
            Text("Previews appear only while KiteHop is active, for new messages from other chats.")
                .font(.footnote).foregroundStyle(Color.muted)
            Panel(title: "Privacy") {
                let method = appLock.method
                Toggle(isOn: Binding(get: { appLock.enabled }, set: appLock.setEnabled)) {
                    Label(method.title, systemImage: method.symbol)
                }.tint(.switchOn).panelRow().disabled(appLock.checking)
                    .accessibilityIdentifier("settings.appLock")
                Divider().padding(.leading, labels.textInset)
                Toggle(isOn: $privacyCover) {
                    Label("Privacy shield", systemImage: "eye.slash")
                }.tint(.switchOn).panelRow().accessibilityIdentifier("settings.privacyCover")
            }
            VStack(alignment: .leading, spacing: 5) {
                if !appLock.locked, let failure = appLock.failure {
                    Text(failure).foregroundStyle(Color.primary).accessibilityIdentifier("settings.appLock.failure")
                }
                Text("Lock KiteHop on this device whenever it enters the background. You can also unlock with your device passcode. Sharing requires a separate check and chat suggestions are hidden.")
                Text("The privacy shield hides content during app switching and system prompts. Pairing codes are always hidden.")
            }.font(.footnote).foregroundStyle(Color.muted)
            Panel(title: "Across devices") {
                Toggle(isOn: Binding(get: { model.relayEnabled }, set: { enabled in
                    if enabled { askRelay = true } else { model.setRelay(false) }
                })) {
                    Label("Clipboard Relay", systemImage: "arrow.left.arrow.right")
                }.tint(.switchOn).panelRow()
                    .accessibilityIdentifier("settings.relay")
                    .alert("Enable Clipboard Relay?", isPresented: $askRelay) {
                        Button("Enable and Request Paste Access") {
                            model.setRelay(true)
                            requestPasteAccess()
                        }
                        Button("Enable only") { model.setRelay(true) }
                        Button("Cancel", role: .cancel) {}
                    } message: {
                        Text(verbatim: String(localized: "While KiteHop is active, newly copied text and images, including passwords and codes, go to connected devices with relay enabled. Incoming copies replace your clipboard. This applies across chats. Clipboard contents aren’t saved.") + "\n\n" + pasteNotice)
                    }
                    .onChange(of: model.relayEnabled) { _, enabled in
                        if !enabled { pasteResult = nil }
                    }
            }
            if model.relayEnabled {
                Text(pasteInstructions).font(.footnote).foregroundStyle(Color.muted)
                Panel {
                    Button(action: requestPasteAccess) {
                        Label {
                            VStack(alignment: .leading, spacing: 3) {
                                Text("Request Paste Access")
                                Text("This check won’t send or save the text.").font(.footnote).foregroundStyle(Color.muted)
                            }
                        } icon: { Image(systemName: "doc.on.clipboard") }
                        .frame(maxWidth: .infinity, alignment: .leading).panelRow()
                    }.buttonStyle(.plain).disabled(!model.foreground)
                        .accessibilityIdentifier("settings.requestPaste")
                    Divider().padding(.leading, labels.textInset)
                    Button(action: openPasteSettings) {
                        PanelActionLabel(title: "Open Settings", icon: "gearshape", external: true)
                    }.buttonStyle(.plain).accessibilityIdentifier("settings.openPasteSettings")
                }
                Text("“Paste from Other Apps” may only appear after the first prompt. Choose “Allow” to avoid repeated prompts. KiteHop won’t retry a denied copy.")
                    .font(.footnote).foregroundStyle(Color.muted)
            } else {
                Text("Clipboard Relay works only while KiteHop is active. Both devices must opt in. iOS may ask before allowing a paste.")
                    .font(.footnote).foregroundStyle(Color.muted)
            }
            Panel(title: "More") {
                link("Privacy & Sync", icon: "lock", route: .privacy)
                Divider().padding(.leading, labels.textInset)
                link("About KiteHop", icon: "shippingbox", route: .about)
                Divider().padding(.leading, labels.textInset)
                link("Diagnostics", icon: "waveform.path.ecg", route: .diagnostics)
            }
        }.labelStyle(labels)
    }

    private func pickerRow<Control: View>(_ title: LocalizedStringKey, icon: String,
                                          @ViewBuilder control: () -> Control) -> some View {
        let stacked = typeSize.isAccessibilitySize
        let layout = stacked ? AnyLayout(VStackLayout(alignment: .leading)) : AnyLayout(HStackLayout())
        return layout {
            Label(title, systemImage: icon).frame(maxWidth: .infinity, alignment: .leading)
            // The menu button supplies the gap between its leading edge and the text.
            control().tint(.hop).padding(.leading, stacked ? labels.iconWidth : 0)
        }.panelRow()
    }

    private func requestPasteAccess() {
        pasteResult = model.requestPasteAccess()
    }

    private var pasteInstructions: LocalizedStringKey {
        switch pasteResult {
        case .readText: "This text was readable. iOS may not ask if you copied it in KiteHop or already allow pasting. Try text from another app to check."
        case .alreadyTried: "This copy was already checked. Copy new text in another app, then return and try again."
        case .unavailable: "Couldn’t read the text. If you denied the request, choose “Allow” in Settings."
        case .noText: "There’s no text on the clipboard. Copy a few non-sensitive words in another app, then return and try again."
        case nil: "Copy a few non-sensitive words in another app, then return and tap “Request Paste Access”."
        }
    }

    private func openPasteSettings() {
        guard let url = URL(string: UIApplication.openSettingsURLString) else { return }
        openURL(url)
    }

    private func link(_ title: LocalizedStringKey, icon: String, route: Route) -> some View {
        NavigationLink(value: route) {
            PanelActionLabel(title: title, icon: icon)
        }.buttonStyle(.plain)
    }
}

struct InfoPage: View {
    let privacy: Bool

    var body: some View {
        PaddedPage {
            Image(privacy ? "KiteMark" : "KiteWordmark").resizable().scaledToFit()
                .frame(width: privacy ? 82 : 196).frame(maxWidth: .infinity).padding(.vertical, 36)
                .accessibilityLabel("KiteHop")
            if privacy {
                Text("New messages in All Devices go to every paired device. Invite devices separately to other chats.")
                Text("When adding a device, choose whether to share past messages, photos and files from All Devices.")
                Text("Clipboard Relay works only while KiteHop is active. Both devices must opt in. iOS may ask before allowing a paste.")
            } else {
                Text("Send messages, photos and files between your own devices.")
                if let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String {
                    Text("Version \(version)").foregroundStyle(Color.muted)
                }
            }
        }.navigationTitle(privacy ? LocalizedStringKey("Privacy & Sync") : "About KiteHop")
    }
}
