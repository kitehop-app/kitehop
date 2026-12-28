import SwiftUI

struct PairingView: View {
    @EnvironmentObject private var model: SampleModel
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var phase
    @State private var adding = false
    @State private var history: String?
    @State private var began = false
    @State private var initialDevices = Set<String>()

    var body: some View {
        NavigationStack {
            PaddedPage {
                if let status = model.status {
                    if status.pairing {
                        attempt(status)
                        Button("Cancel pairing", role: .destructive) { model.perform(.cancel) }
                    } else if status.pending {
                        Text("The result is pending. Keep the original device online.")
                        if !status.error.isEmpty { failure(status.error) }
                        Button("Check pairing result") { model.perform(.checkPairing(name: model.deviceName)) }
                            .buttonStyle(PrimaryButtonStyle())
                    } else if began && ["added", "joined"].contains(status.step) {
                        Image(systemName: "checkmark.circle.fill").font(.system(size: 60)).foregroundStyle(Color.hop)
                        Text("Paired").font(.title.bold())
                        if let directory = model.directory {
                            let added = directory.paired.filter { !initialDevices.contains($0.id) }
                            if added.count == 1, let peer = added.first { Text(verbatim: peer.title).font(.headline) }
                            Text("\(directory.paired.count + 1) devices").foregroundStyle(Color.muted)
                        }
                        Text("New messages in All Devices go to every paired device. Invite devices separately to other chats.")
                        Button("Done") { dismiss() }.buttonStyle(PrimaryButtonStyle())
                    } else {
                        if status.step == "failed" { failure(status.error) }
                        if adding {
                            historyPicker
                        } else {
                            connection(status)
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
                        Button("Close") { dismiss() }.disabled(model.busy)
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
                    adding = false
                    history = nil
                }
            }
        }
        .interactiveDismissDisabled(model.status?.pairing == true || model.busy)
        .tint(.hop).operationAlert(model)
    }

    @ViewBuilder private func connection(_ status: Snapshot) -> some View {
        HStack(spacing: 22) {
            Image(systemName: "laptopcomputer")
            Image("Rabbit").renderingMode(.template).resizable().scaledToFit().frame(width: 50)
                .foregroundStyle(Color.hop)
            Image(systemName: "iphone")
        }.font(.system(size: 36)).foregroundStyle(Color.muted)
            .frame(maxWidth: .infinity).padding(.vertical, 38).accessibilityHidden(true)
        Text("Connect another device").font(.title2.bold())
        Text("Open KiteHop on both devices and connect them to the same network. Keep both apps open until pairing finishes.")
            .foregroundStyle(Color.muted)
        Button("Add a new device") { history = nil; adding = true }
            .buttonStyle(PrimaryButtonStyle())
        if !status.grouped {
            Panel(title: "Connect to an existing device") { AddressForm(paired: false) }
        } else {
            Text("To restore a connection to a paired device, use Reconnect in Diagnostics.")
                .font(.footnote).foregroundStyle(Color.muted)
        }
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
        Button("Back") { history = nil; adding = false }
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
        case "waiting_join":
            Text("Waiting for the new device").font(.title2.bold())
            Text("On your new device, choose Add Device and connect to this device.")
            ForEach(LocalSubnet.addresses(port: status.port), id: \.self) { address in
                Text(verbatim: address).font(.callout.monospaced()).textSelection(.enabled)
            }
            ProgressView()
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
            Text("Enter these digits on your existing device. Wait until it says they match.")
            Text(verbatim: "\(status.code.prefix(3)) \(status.code.suffix(3))")
                .font(.system(.largeTitle, design: .rounded).weight(.bold)).monospacedDigit()
                .tracking(4).foregroundStyle(Color.hop).frame(maxWidth: .infinity, minHeight: 84)
                .background(Color.field, in: RoundedRectangle(cornerRadius: 18)).privacySensitive()
            if status.step == "confirm" && !status.token.isEmpty {
                Text("Does the other device say the digits match?").font(.headline)
                Button("Yes, pair this device") { model.perform(.confirm(token: status.token, accept: true)) }
                    .buttonStyle(PrimaryButtonStyle())
                Button("No, cancel pairing", role: .destructive) {
                    model.perform(.confirm(token: status.token, accept: false))
                }
            }
        default:
            ProgressView("Connecting…")
        }
    }

    private func failure(_ code: String) -> some View {
        let text: LocalizedStringKey
        switch code {
        case "canceled": text = "Pairing canceled."
        case "timeout": text = "Pairing timed out. Start again with fresh digits."
        case "storage": text = "Check local storage and Keychain access."
        case "not_committed": text = "The other device did not finish pairing. Start again."
        default: text = "Could not pair. Don’t confirm on the new device. Check the address and start again."
        }
        return Label(text, systemImage: "exclamationmark.triangle").foregroundStyle(Color.hop)
    }
}

private struct DigitsEntry: View {
    @EnvironmentObject private var model: SampleModel
    let token: String
    @State private var digits = ""

    var body: some View {
        Text("Enter the six digits on the new device").font(.title2.bold())
        TextField("Six digits", text: $digits).keyboardType(.numberPad)
            .font(.largeTitle.monospacedDigit()).multilineTextAlignment(.center)
            .padding().background(Color.field, in: RoundedRectangle(cornerRadius: 18))
            .privacySensitive().onChange(of: digits) { value in
                digits = String(value.filter { $0.isASCII && $0.isNumber }.prefix(6))
            }
        Button("Check digits") {
            model.perform(.digits(token: token, value: digits))
            digits = ""
        }.buttonStyle(PrimaryButtonStyle()).disabled(token.isEmpty || digits.count != 6)
    }
}

struct AddressForm: View {
    @EnvironmentObject private var model: SampleModel
    let paired: Bool
    @State private var address = ""
    private var target: String { address.trimmingCharacters(in: .whitespacesAndNewlines) }

    var body: some View {
        VStack(alignment: .leading, spacing: 15) {
            if !paired {
                Text("Choose Add a new device on your existing device. Select its address below or enter it manually.")
                    .font(.subheadline).foregroundStyle(Color.muted)
            }
            if model.discoveryFailed || model.peerError {
                Text("Discovery unavailable. Check Local Network permission or enter an address.")
                    .foregroundStyle(Color.muted)
            }
            ForEach(model.nearby, id: \.self) { peer in
                Button { address = peer } label: {
                    HStack {
                        Text(verbatim: peer).font(.callout.monospaced())
                        Spacer()
                        if peer == target { Image(systemName: "checkmark") }
                    }
                }
            }
            Button("Scan again") { model.scan() }
            TextField("Address and port", text: $address).textFieldStyle(.roundedBorder)
                .keyboardType(.asciiCapable).autocorrectionDisabled().textInputAutocapitalization(.never)
            Button(LocalizedStringKey(paired ? "Connect" : "Start pairing")) {
                model.perform(paired ? .connect(target) : .pair(address: target, name: model.deviceName))
            }.disabled(target.isEmpty)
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
