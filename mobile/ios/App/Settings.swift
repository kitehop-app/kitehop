import SwiftUI

struct SettingsPage: View {
    @EnvironmentObject private var model: SampleModel
    @AppStorage("appearance") private var appearance = "system"
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.openURL) private var openURL
    @State private var jumping = false
    @State private var askRelay = false
    let directory: ChatDirectory

    private let pasteHelp = String(localized: "To avoid repeated prompts, open Settings → KiteHop → Paste from Other Apps and choose Allow. This option may appear only after your first paste. If you deny access, this copy is skipped.")

    var body: some View {
        PaddedPage {
            PageHeader(title: "Settings") {}
            HStack(spacing: 13) {
                Button {
                    guard !reduceMotion, !jumping else { return }
                    withAnimation(.easeOut(duration: 0.18)) { jumping = true }
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.18) {
                        withAnimation(.spring(response: 0.35, dampingFraction: 0.58)) { jumping = false }
                    }
                } label: {
                    Image("Amber").resizable().scaledToFit().frame(width: 54)
                        .offset(y: jumping ? -10 : 0)
                }.accessibilityLabel("Hop").disabled(reduceMotion)
                VStack(alignment: .leading, spacing: 5) {
                    Image("Wordmark").renderingMode(.template).resizable().scaledToFit()
                        .frame(width: 98).accessibilityLabel("KiteHop")
                    Text(verbatim: directory.local?.title ?? model.deviceName).font(.footnote).foregroundStyle(Color.muted)
                }
            }.padding(.vertical, 9)
            Panel(title: "General") {
                if let preference = directory.status.preferences?.presentation {
                    HStack {
                        Label("In-app previews", systemImage: "bell")
                        Spacer()
                        Picker("In-app previews", selection: Binding(get: { preference }, set: { newValue in
                            model.submit(.api(directory.primary.path + "/preferences", ChatInput(preview: newValue)),
                                         returning: DeviceStatus.Preferences.self) { _ in }
                        })) {
                            Text("Hide content").tag("private")
                            Text("Source only").tag("source")
                            Text("Full content").tag("full")
                        }.labelsHidden().disabled(model.busy)
                    }.frame(minHeight: 58)
                    Divider()
                }
                HStack {
                    Label("Appearance", systemImage: "circle.lefthalf.filled")
                    Spacer()
                    Picker("Appearance", selection: $appearance) {
                        Text("System").tag("system")
                        Text("Light").tag("light")
                        Text("Dark").tag("dark")
                    }.labelsHidden()
                }.frame(minHeight: 58)
            }
            Text("Previews appear only while KiteHop is active, for new messages from other chats.")
                .font(.footnote).foregroundStyle(Color.muted)
            Panel(title: "Across devices") {
                Toggle(isOn: Binding(get: { model.relayEnabled }, set: { enabled in
                    if enabled { askRelay = true } else { model.setRelay(false) }
                })) {
                    Label("Clipboard Relay", systemImage: "arrow.left.arrow.right")
                }.tint(.amber).frame(minHeight: 58)
                    .accessibilityIdentifier("settings.relay")
                    .alert("Enable Clipboard Relay?", isPresented: $askRelay) {
                        Button("Enable and Open Settings") {
                            model.setRelay(true)
                            openPasteSettings()
                        }
                        Button("Enable only") { model.setRelay(true) }
                        Button("Cancel", role: .cancel) {}
                    } message: {
                        Text(verbatim: String(localized: "While KiteHop is active, newly copied text and images, including passwords and codes, go to connected devices with relay enabled. Incoming copies replace your clipboard. This applies across chats. Clipboard contents aren’t saved.") + "\n\n" + pasteHelp)
                    }
            }
            if model.relayEnabled {
                Panel {
                    Button(action: openPasteSettings) {
                        HStack(spacing: 10) {
                            Label("Paste settings", systemImage: "doc.on.clipboard")
                            Spacer()
                            Image(systemName: "arrow.up.forward").foregroundStyle(Color.muted).accessibilityHidden(true)
                        }.frame(minHeight: 54).contentShape(Rectangle())
                    }.buttonStyle(.plain)
                }
                Text(verbatim: pasteHelp)
                    .font(.footnote).foregroundStyle(Color.muted)
            } else {
                Text("Clipboard Relay works only while KiteHop is active. Both devices must opt in. iOS may ask before allowing a paste.")
                    .font(.footnote).foregroundStyle(Color.muted)
            }
            Panel(title: "More") {
                link("Privacy & Sync", icon: "lock", route: .privacy)
                Divider()
                link("About KiteHop", icon: "shippingbox", route: .about)
                Divider()
                link("Diagnostics", icon: "waveform.path.ecg", route: .diagnostics)
            }
        }
    }

    private func openPasteSettings() {
        guard let url = URL(string: UIApplication.openSettingsURLString) else { return }
        openURL(url)
    }

    private func link(_ title: LocalizedStringKey, icon: String, route: Route) -> some View {
        NavigationLink(value: route) {
            HStack { Label(title, systemImage: icon); Spacer(); MoreIndicator() }
                .frame(minHeight: 58).contentShape(Rectangle())
        }.buttonStyle(.plain)
    }
}

struct InfoPage: View {
    let privacy: Bool

    var body: some View {
        PaddedPage {
            Image("Amber").resizable().scaledToFit().frame(width: 82)
                .frame(maxWidth: .infinity).padding(.vertical, 36)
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
