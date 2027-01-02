import SwiftUI

struct PairingView: View {
    @EnvironmentObject private var model: SampleModel
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var phase
    private enum Setup { case nearby, manual, invite }
    @State private var setup = Setup.nearby
    @State private var history: String?
    @State private var began = false
    @State private var restore = false
    @State private var initialDevices = Set<String>()

    var body: some View {
        NavigationStack {
            PaddedPage {
                if let status = model.status {
                    if status.pairing {
                        attempt(status)
                        if status.step != "confirm" || status.token.isEmpty {
                            Button("Cancel pairing", role: .destructive) { model.perform(.cancel) }
                                .buttonStyle(SecondaryButtonStyle()).frame(maxWidth: .infinity)
                        }
                    } else if status.pending {
                        Text("The result is pending. Keep the original device online.")
                        if !status.error.isEmpty { failure(status.error) }
                        Button("Check pairing result") { model.perform(.checkPairing(name: model.deviceName)) }
                            .buttonStyle(PrimaryButtonStyle())
                    } else if began && ["added", "joined"].contains(status.step) {
                        Image(systemName: "checkmark.circle.fill").font(.system(size: 60)).foregroundStyle(Color.hop)
                        Text("Paired").font(.title.bold())
                        if status.restore == true, status.step == "added" {
                            if !status.error.isEmpty || status.replacement == nil {
                                Text("Paired, but the restore request could not be saved. The previous device is unchanged.")
                                    .foregroundStyle(.red)
                            } else if let directory = model.directory {
                                RestoreInbox(directory: directory, target: status.replacement)
                                    .id([directory.primary.device, directory.primary.path, status.replacement ?? ""])
                            }
                        } else if status.restore == true {
                            Text("On the other device, confirm which old device to replace and which chats to restore. Keep both apps open.")
                        } else if let directory = model.directory {
                            let added = directory.paired.filter { !initialDevices.contains($0.id) }
                            if added.count == 1, let peer = added.first { Text(verbatim: peer.title).font(.headline) }
                            Text("\(directory.paired.count + 1) devices").foregroundStyle(Color.muted)
                        }
                        if status.restore != true {
                            Text("New messages in All Devices go to every paired device. Invite devices separately to other chats.")
                        }
                        Button("Done") { dismiss() }.buttonStyle(PrimaryButtonStyle())
                    } else {
                        if status.step == "failed", status.error != "canceled" { failure(status.error) }
                        if status.grouped || setup == .invite {
                            historyPicker
                        } else if setup == .manual {
                            manual
                        } else {
                            nearby
                        }
                    }
                } else {
                    ProgressView()
                }
            }
            .disabled(model.busy)
            .navigationTitle("Add Device").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                if model.status?.pairing != true {
                    ToolbarItem(placement: .cancellationAction) {
                        let canGoBack = setup != .nearby && model.status?.grouped == false && model.status?.pending == false
                        SheetButton(canGoBack ? "Back" : "Close", icon: canGoBack ? "chevron.backward" : "xmark") {
                            history = nil
                            if canGoBack {
                                setup = .nearby
                            } else {
                                dismiss()
                            }
                        }.disabled(model.busy)
                    }
                }
                if model.busy { ToolbarItem { ProgressView() } }
            }
            .onAppear {
                initialDevices = Set(model.directory?.paired.map(\.id) ?? [])
                if model.status?.pairing == true || model.status?.pending == true { began = true }
            }
            .onChange(of: model.status?.step) { _ in
                guard let status = model.status else { return }
                if status.pairing || status.pending {
                    began = true
                    setup = .nearby
                    history = nil
                }
            }
        }
        .interactiveDismissDisabled(model.status?.pairing == true || model.busy)
        .tint(.controlInk).operationAlert(model)
    }

    private var nearby: some View {
        VStack(spacing: 20) {
            HStack(spacing: 20) {
                Image(systemName: "laptopcomputer")
                Image("KiteMark").resizable().scaledToFit().frame(width: 53)
                Image(systemName: UIDevice.current.userInterfaceIdiom == .pad ? "ipad" : "iphone")
            }
            .font(.system(size: 37, weight: .medium)).foregroundStyle(Color.muted)
            .frame(maxWidth: .infinity).padding(.vertical, 20).accessibilityHidden(true)
            VStack(spacing: 9) {
                Text("Pair with a nearby device").font(.title2.bold())
                Text("Send messages, photos and files between your own devices.")
                    .font(.subheadline)
                Text("On your other device, tap + in Devices and choose what to share. Keep both devices on the same network.")
                    .font(.subheadline).foregroundStyle(Color.muted)
            }.multilineTextAlignment(.center)
            identityChoice
            VStack(spacing: 7) {
                Button {
                    if model.discoveryFailed || model.peerError { model.scan() }
                    model.perform(.nearby(name: model.deviceName, restore: restore))
                } label: {
                    Label("Find nearby device", systemImage: "magnifyingglass")
                }.buttonStyle(PrimaryButtonStyle())
                Button("Can’t find your device?") { setup = .manual }
                    .buttonStyle(SecondaryButtonStyle())
            }
            if !restore {
                startHere
            }
        }.frame(maxWidth: 475).frame(maxWidth: .infinity)
    }

    private var identityChoice: some View {
        VStack(alignment: .leading, spacing: 10) {
            Picker("Device identity", selection: $restore) {
                Text("New identity").tag(false)
                Text("Restore identity").tag(true)
            }.pickerStyle(.segmented)
            if restore {
                Text("After pairing, confirm the old device and choose chats on your other device. Each selected chat includes its available history.")
            } else {
                Text("Add this as a separate device. Existing devices stay paired.")
            }
        }.font(.subheadline).foregroundStyle(Color.muted)
    }

    private var startHere: some View {
        VStack(spacing: 20) {
            Divider()
            Button {
                history = nil
                setup = .invite
            } label: {
                HStack(spacing: 12) {
                    Image(systemName: "plus.circle").font(.title2).foregroundStyle(Color.controlInk)
                    VStack(alignment: .leading, spacing: 4) {
                        Text("Start pairing here").font(.headline)
                        Text("Use this if your other device is searching.").font(.subheadline).foregroundStyle(Color.muted)
                    }
                    Spacer(minLength: 0)
                    MoreIndicator()
                }
                .multilineTextAlignment(.leading)
                .padding(16).background(Color.panel, in: RoundedRectangle(cornerRadius: 17))
            }.buttonStyle(.plain)
        }.frame(maxWidth: 475).frame(maxWidth: .infinity)
    }

    @ViewBuilder private var manual: some View {
        Text("Connect manually").font(.title2.bold()).padding(.top)
        Text("Check that both devices are on the same network and that KiteHop can access your local network.")
            .foregroundStyle(Color.muted)
        identityChoice
        Panel { AddressForm(paired: false, restore: restore) }
        Button("Try nearby again") {
            model.scan()
            setup = .nearby
        }.buttonStyle(SecondaryButtonStyle())
    }

    @ViewBuilder private var historyPicker: some View {
        Text("Share history from All Devices?").font(.title2.bold()).padding(.top)
        Text("The new device automatically joins All Devices. Other chats require a separate invitation.")
            .foregroundStyle(Color.muted)
        option("new", "New messages only", "Receive messages and files shared after joining.")
        option("all", "All history", "Include existing messages, photos and files.")
        if history == "new" {
            Text("To share only new messages, update KiteHop on all devices first.")
                .font(.footnote).foregroundStyle(Color.muted)
        }
        Button("Start pairing") {
            guard let history else { return }
            model.perform(.add(name: model.deviceName, history: history))
            self.history = nil
        }.buttonStyle(PrimaryButtonStyle()).disabled(history == nil)
    }

    private func option(_ key: String, _ title: LocalizedStringKey, _ detail: LocalizedStringKey) -> some View {
        Button { history = key } label: {
            HStack {
                VStack(alignment: .leading, spacing: 6) {
                    Text(title).font(.headline)
                    Text(detail).font(.subheadline).foregroundStyle(Color.muted)
                }
                Spacer()
                Image(systemName: history == key ? "checkmark.circle.fill" : "circle")
                    .foregroundStyle(history == key ? Color.hop : .muted).font(.title2)
            }.padding(17).background(Color.panel, in: RoundedRectangle(cornerRadius: 17))
        }.buttonStyle(.plain).accessibilityAddTraits(history == key ? .isSelected : [])
    }

    @ViewBuilder private func attempt(_ status: Snapshot) -> some View {
        switch status.step {
        case "searching":
            ProgressView().controlSize(.large).tint(.hop)
                .frame(maxWidth: .infinity).padding(.top, 34)
            Text("Looking for your device…").font(.title2.bold())
            Text("Keep KiteHop open on both devices. On the other one, start pairing and wait for the six digits.")
                .foregroundStyle(Color.muted)
            if model.discoveryFailed || model.peerError {
                Label("Check Local Network access for KiteHop in Settings.", systemImage: "exclamationmark.triangle")
                    .foregroundStyle(.red)
            }
        case "waiting_join":
            Text("Waiting for the other device").font(.title2.bold())
            Text("On the other device, tap Find nearby device. Keep this screen open.")
                .foregroundStyle(Color.muted)
            ProgressView().tint(.hop)
            DisclosureGroup("Show address for manual setup") {
                ForEach(LocalSubnet.addresses(port: status.port), id: \.self) { address in
                    Text(verbatim: address).font(.callout.monospaced()).textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading).padding(.vertical, 5)
                }
            }
        case "digits":
            DigitsEntry(token: status.token).id(status.token)
        case "matched":
            Text("Digits match").font(.title2.bold())
                .background {
                    if phase == .active && !status.token.isEmpty {
                        MatchReceipt {
                            guard phase == .active, !model.busy, model.actionError == nil,
                                  model.status?.step == "matched",
                                  model.status?.token == status.token else { return false }
                            model.perform(.acknowledge(status.token))
                            return true
                        }.id(status.token)
                    }
                }
            Text("Confirm the match on your new device.")
        case "code", "confirm":
            if status.step == "code" {
                Text("Scan with your paired device or enter the six digits there.")
                PairingCodeImage(digits: status.code).protectPairingDigits()
            }
            Text(verbatim: "\(status.code.prefix(3)) \(status.code.suffix(3))")
                .font(.system(.largeTitle, design: .rounded).weight(.bold)).monospacedDigit()
                .tracking(4).foregroundStyle(Color.hop).frame(maxWidth: .infinity, minHeight: 84)
                .background(Color.field, in: RoundedRectangle(cornerRadius: 18)).protectPairingDigits()
            if status.step == "confirm" && !status.token.isEmpty {
                Text("Does the other device say the digits match?").font(.headline)
                Button("Yes, pair this device") { model.perform(.confirm(token: status.token, accept: true)) }
                    .buttonStyle(PrimaryButtonStyle())
                Button("No, cancel pairing", role: .destructive) {
                    model.perform(.confirm(token: status.token, accept: false))
                }.buttonStyle(SecondaryButtonStyle()).frame(maxWidth: .infinity)
            }
        default:
            ProgressView("Connecting…")
        }
    }

    private func failure(_ code: String) -> some View {
        let text: LocalizedStringKey
        switch code {
        case "canceled": text = "Pairing canceled."
        case "timeout": text = "Pairing timed out. Make sure the other device is waiting, then try again."
        case "restore_unavailable": text = "Update KiteHop on the other device and start pairing from Devices to restore an identity."
        case "storage": text = "Check local storage and Keychain access."
        case "not_committed": text = "The other device did not finish pairing. Start again."
        default: text = "Could not pair. Discard any digits and start again on both devices."
        }
        return Label(text, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
    }
}

private struct DigitsEntry: View {
    @EnvironmentObject private var model: SampleModel
    let token: String
    @State private var digits = ""

    var body: some View {
        Text("Verify the new device").font(.title2.bold())
        ScanPairingCode { code in
            guard !model.busy, !token.isEmpty, model.status?.step == "digits",
                  model.status?.token == token else { return }
            digits = ""
            model.perform(.digits(token: token, value: code))
        }.disabled(model.busy)
        Text("Enter the six digits on the new device").font(.subheadline).foregroundStyle(Color.muted)
        PairingDigits(text: $digits).frame(maxWidth: 398).frame(maxWidth: .infinity).protectPairingDigits()
        Button("Check digits") {
            model.perform(.digits(token: token, value: digits))
            digits = ""
        }.buttonStyle(PrimaryButtonStyle()).disabled(token.isEmpty || digits.count != 6)
    }
}

struct AddressForm: View {
    @EnvironmentObject private var model: SampleModel
    let paired: Bool
    var restore = false
    @State private var address = ""
    private var target: String { address.trimmingCharacters(in: .whitespacesAndNewlines) }

    var body: some View {
        VStack(alignment: .leading, spacing: 15) {
            if !paired {
                Text("Enter the address shown on the other device’s pairing screen.")
                    .font(.subheadline).foregroundStyle(Color.muted)
            }
            if paired && (model.discoveryFailed || model.peerError) {
                Text("Discovery unavailable. Check Local Network permission or enter an address.")
                    .foregroundStyle(Color.muted)
            }
            ForEach(paired ? model.nearby : [], id: \.self) { peer in
                Button { address = peer } label: {
                    HStack {
                        Text(verbatim: peer).font(.callout.monospaced())
                        Spacer()
                        if peer == target { Image(systemName: "checkmark").foregroundStyle(Color.hop) }
                    }
                }
            }
            if paired { Button("Scan again") { model.scan() }.buttonStyle(SecondaryButtonStyle()) }
            TextField("Address and port", text: $address).textFieldStyle(.roundedBorder).tint(.hop)
                .keyboardType(.asciiCapable).autocorrectionDisabled().textInputAutocapitalization(.never)
            Button(LocalizedStringKey(paired ? "Connect" : "Start pairing")) {
                model.perform(paired ? .connect(target) : .pair(address: target, name: model.deviceName, restore: restore))
            }.buttonStyle(PrimaryButtonStyle()).disabled(target.isEmpty)
        }.padding(.vertical)
    }
}

// View appearance precedes presentation. Wait for a full on-screen frame
// while the scene is active before letting the other device ask for consent.
struct DisplayGate {
    private var presented = false
    private var retryAfter: TimeInterval = 0

    mutating func ready(visible: Bool, at time: TimeInterval) -> Bool {
        guard visible else { presented = false; return false }
        defer { presented = true }
        guard presented, time >= retryAfter else { return false }
        retryAfter = time + 0.4
        return true
    }

    @MainActor static func visible(_ view: UIView) -> Bool {
        var rect = view.bounds
        var current = view
        while !rect.isEmpty {
            if current.isHidden || current.alpha < 0.99 { return false }
            if current is UIWindow || current.clipsToBounds {
                rect = rect.intersection(current.bounds)
                if rect.isEmpty { return false }
            }
            guard let parent = current.superview else { return true }
            rect = current.convert(rect, to: parent)
            current = parent
        }
        return false
    }
}

private struct MatchReceipt: UIViewRepresentable {
    let send: @MainActor () -> Bool

    func makeUIView(context: Context) -> ReceiptView { ReceiptView() }
    func updateUIView(_ view: ReceiptView, context: Context) { view.send = send }
    static func dismantleUIView(_ view: ReceiptView, coordinator: ()) { view.stop() }

    final class ReceiptView: UIView {
        var send: (() -> Bool)?
        private var link: CADisplayLink?
        private var gate = DisplayGate()

        override func didMoveToWindow() {
            stop()
            if window != nil {
                link = CADisplayLink(target: self, selector: #selector(frameShown))
                link?.add(to: .main, forMode: .common)
            }
        }

        func stop() {
            link?.invalidate()
            link = nil
            gate = DisplayGate()
        }

        @objc private func frameShown() {
            let visible = window?.windowScene?.activationState == .foregroundActive &&
                window?.isKeyWindow == true && DisplayGate.visible(self)
            if gate.ready(visible: visible, at: CACurrentMediaTime()) {
                // The bound token disappearing in a fresh snapshot retires the
                // display link. A dropped attempt alone must not silence it.
                _ = send?()
            }
        }
    }
}
