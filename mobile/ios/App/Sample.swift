import SwiftUI

@main
struct KiteHopSample: App {
    var body: some Scene {
        WindowGroup { SampleView() }
    }
}

private struct SampleView: View {
    @Environment(\.scenePhase) private var phase
    @StateObject private var model = SampleModel()

    var body: some View {
        NavigationStack {
            List {
                if let problem = model.problem {
                    Section { Label(problem, systemImage: "exclamationmark.triangle").foregroundStyle(.orange) }
                }
                if let status = model.status {
                    identity(status)
                    if status.grouped {
                        messages(status)
                        addressSection(paired: true)
                    } else {
                        pairing(status)
                    }
                } else {
                    Section {
                        Label("Sync a test message", systemImage: "iphone.and.arrow.forward")
                            .font(.headline)
                        Text("Open the local database, then find a computer running KiteHop on this network.")
                        Button("Open local database") { model.perform(.open) }
                    }
                }
            }
            .disabled(model.busy)
            .scrollDismissesKeyboard(.interactively)
            .navigationTitle("KiteHop")
            .toolbar { if model.busy { ProgressView() } }
        }
        .opacity(phase == .active ? 1 : 0)
        .onAppear { model.observe(phase) }
        .onChange(of: phase) { model.observe($0) }
    }

    @ViewBuilder private func identity(_ s: Snapshot) -> some View {
        Section("This device") {
            Label(LocalizedStringKey(s.grouped ? "Paired" : "Not paired"), systemImage: s.grouped ? "link" : "link.badge.plus")
            LabeledContent("Listening port", value: String(s.port))
            LabeledContent("Connected via mutual TLS", value: String(s.online))
            identifier("Device ID", s.id)
            if !s.pairing {
                Button("Reopen database and check identity") { model.perform(.reopen(nil)) }
            }
        }
        if let check = model.check {
            Section("SQLite check") {
                switch check.result {
                case .identityOnly: Label("Device ID unchanged", systemImage: "checkmark.circle")
                case .matched: Label("Device ID, message ID, sender and text match", systemImage: "checkmark.circle")
                case .changedIdentity:
                    Label("Device ID changed", systemImage: "exclamationmark.triangle")
                    identifier("Previous device ID", check.previousID)
                case .missingMessage: Label("The message was missing or different after reopening", systemImage: "exclamationmark.triangle")
                }
                LabeledContent("Previous port", value: String(check.previousPort))
                if let id = check.messageID { identifier("Checked message ID", id) }
            }
        }
    }

    @ViewBuilder private func pairing(_ s: Snapshot) -> some View {
        if s.pairing {
            Section("Pairing") {
                if s.step == "connecting" {
                    Label("Connecting…", systemImage: "network")
                    Button("Cancel pairing", role: .cancel) { model.perform(.cancel) }
                } else {
                    Text(verbatim: s.code)
                        .font(.system(.largeTitle, design: .monospaced).weight(.semibold))
                        .tracking(4).privacySensitive()
                    if s.step == "confirm" && !s.token.isEmpty {
                        Text("Does the computer say the digits match?")
                        Button("Yes, pair this device") { model.perform(.confirm(token: s.token, accept: true)) }
                        Button("No, cancel pairing", role: .destructive) {
                            model.perform(.confirm(token: s.token, accept: false))
                        }
                    } else {
                        Text("Enter these six digits on the computer. Wait for it to confirm a match.")
                        Button("Cancel pairing", role: .cancel) { model.perform(.cancel) }
                    }
                }
            }
        } else if s.pending {
            Section("Pairing") {
                if s.step == "waiting" && !s.error.isEmpty {
                    switch s.error {
                    case "storage": Text("Check local storage and Keychain access.")
                    case "timeout": Text("The check timed out. Try checking again.")
                    default: Text("Couldn’t check the pairing result. Try again.")
                    }
                }
                Text("The result is pending. Keep the original computer online.")
                Button("Check pairing result") { model.perform(.checkPairing(name: model.deviceName)) }
            }
        } else {
            if s.step == "failed" {
                Section { Text(pairingFailure(s.error)) }
            }
            addressSection(paired: false)
        }
    }

    private func pairingFailure(_ code: String) -> LocalizedStringKey {
        switch code {
        case "canceled": return "Pairing canceled."
        case "timeout": return "Pairing timed out. Start again with fresh digits."
        case "storage": return "Check local storage and Keychain access."
        case "not_committed": return "The computer did not finish pairing. Start again."
        default: return "Could not pair. Check the address and run kitehop add again."
        }
    }

    private func addressSection(paired: Bool) -> some View {
        Section(LocalizedStringKey(paired ? "Reconnect" : "Pair with a computer")) {
            if !paired {
                Text("Run kitehop add on the computer. Select the address it shows or enter it below.")
            }
            if model.discoveryFailed || model.peerError {
                Text("Discovery unavailable. Check Local Network permission or enter an address.")
            }
            ForEach(model.nearby, id: \.self) { address in
                Button {
                    model.address = address
                } label: {
                    HStack {
                        Text(verbatim: address).font(.system(.body, design: .monospaced))
                        Spacer()
                        if address == model.target { Image(systemName: "checkmark") }
                    }
                }
            }
            Button("Scan again") { model.scan() }
            TextField("Address and port", text: $model.address)
                .keyboardType(.asciiCapable).autocorrectionDisabled().textInputAutocapitalization(.never)
            Button(LocalizedStringKey(paired ? "Connect" : "Start pairing")) {
                if paired { model.perform(.connect(model.target)) }
                else { model.perform(.pair(address: model.target, name: model.deviceName)) }
            }.disabled(model.target.isEmpty)
        }
    }

    @ViewBuilder private func messages(_ s: Snapshot) -> some View {
        Section("Sync test") {
            Text("Send a short, unique message from the computer. Compare its ID and text here, then reopen the database.")
            TextField("Test message", text: $model.draft, axis: .vertical).lineLimit(1...4)
            Button("Send from this device") { model.perform(.send(model.draft)) }
                .disabled(model.draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                    || model.draft.utf8.count > 4096)
            if let id = model.sentID { identifier("Local message ID", id) }
        }
        Section {
            if s.messages.isEmpty { Text("No messages yet.") }
            ForEach(s.messages.reversed()) { message in
                VStack(alignment: .leading, spacing: 10) {
                    Text(LocalizedStringKey(message.author == s.id ? "This device" : "Other device"))
                        .font(.subheadline.weight(.semibold)).foregroundStyle(.secondary)
                    Text(verbatim: message.text).textSelection(.enabled)
                    identifier("Message ID", message.id)
                    identifier("Sender ID", message.author)
                    if s.canVerify(message) {
                        Button("Reopen and verify this message") { model.perform(.reopen(message)) }
                            .buttonStyle(.bordered)
                    }
                }.padding(.vertical, 4)
            }
        } header: { Text("Recent messages") } footer: {
            Text("Up to 20 messages. Long text may be shortened. Only short messages from other devices can be verified.")
        }
    }

    private func identifier(_ label: LocalizedStringKey, _ id: String) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(label).font(.caption).foregroundStyle(.secondary)
            Text(verbatim: id).font(.system(.caption, design: .monospaced))
                .textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
        }
    }
}
