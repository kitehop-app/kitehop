import SwiftUI

struct DiagnosticsView: View {
    @EnvironmentObject private var model: SampleModel
    @ScaledMetric(relativeTo: .body) private var iconWidth = PanelLabelStyle.standardWidth

    var body: some View {
        List {
            if let status = model.status {
                identity(status)
                if status.grouped {
                    messages(status)
                    Section("Reconnect") { AddressForm(paired: true).buttonStyle(.borderless) }
                }
            }
        }
        .disabled(model.busy)
        .scrollDismissesKeyboard(.interactively)
        .navigationTitle("Diagnostics")
    }

    private func statusLabel(_ title: LocalizedStringKey, _ icon: String) -> some View {
        Label(title, systemImage: icon).labelStyle(PanelLabelStyle(iconWidth: iconWidth))
    }

    @ViewBuilder private func identity(_ s: Snapshot) -> some View {
        Section("This device") {
            statusLabel(s.grouped ? "Paired" : "Not paired", s.grouped ? "link" : "link.badge.plus")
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
                case .identityOnly: statusLabel("Device ID unchanged", "checkmark.circle")
                case .matched: statusLabel("Device ID, message ID, sender and text match", "checkmark.circle")
                case .changedIdentity:
                    statusLabel("Device ID changed", "exclamationmark.triangle")
                    identifier("Previous device ID", check.previousID)
                case .missingMessage: statusLabel("The message was missing or different after reopening", "exclamationmark.triangle")
                }
                LabeledContent("Previous port", value: String(check.previousPort))
                if let id = check.messageID { identifier("Checked message ID", id) }
            }
        }
    }

    @ViewBuilder private func messages(_ s: Snapshot) -> some View {
        Section("Sync test") {
            Text("Send a short, unique message from the computer. Compare its ID and text here, then reopen the database.")
            TextField("Test message", text: $model.draft, axis: .vertical).lineLimit(1...4).tint(.hop)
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
