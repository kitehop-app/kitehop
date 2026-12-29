import SwiftUI

struct RestoreRequest: Decodable, Identifiable, Equatable, Sendable {
    struct List: Decodable, Sendable { let requests: [RestoreRequest] }
    struct Room: Decodable, Identifiable, Equatable, Sendable {
        let id: String
        let name: String
        let state: String?
    }
    struct Option: Decodable, Identifiable, Equatable, Sendable {
        var id: String { device }
        let device: String
        let chats: [Room]
    }

    var id: String { replacement }
    let replacement: String
    let previous: String?
    let state: String
    let reason: String?
    let options: [Option]
    let chats: [Room]

    // The directory is a display aid. Only the service's current, verified
    // options may be selected, even if two devices use the same name.
    func approval(owner: String, previous: String, rooms: Set<String>) -> ChatInput? {
        guard state == "choose", reason == nil, previous != owner, previous != replacement,
              let option = options.first(where: { $0.device == previous }),
              rooms.isSubset(of: Set(option.chats.map(\.id))) else { return nil }
        return ChatInput(device: owner, replacement: replacement, previous: previous, chats: rooms.sorted())
    }
}

struct RestoreInbox: View {
    @EnvironmentObject private var model: SampleModel
    let directory: ChatDirectory
    var target: String?
    @State private var requests: [RestoreRequest] = []
    @State private var failed = false
    @State private var submitting = false
    @State private var revision = 0

    private struct Refresh: Equatable {
        let owner: String
        let path: String
        let target: String?
        let busy: Bool
        let session: Int
        let write: Int
        let active: Bool
        let revision: Int
    }

    private var scope: Refresh {
        Refresh(owner: directory.primary.device, path: directory.primary.path + "/restore",
                target: target, busy: model.busy, session: model.readSession, write: model.revision,
                active: model.foreground && model.directory != nil, revision: revision)
    }

    var body: some View {
        let refresh = scope
        VStack(spacing: 12) {
            if failed && (!requests.isEmpty || target != nil) {
                Button("Retry device recovery") { revision += 1 }.buttonStyle(SecondaryButtonStyle())
            }
            ForEach(requests) { request in
                RestoreCard(directory: directory, request: request) { input in
                    guard !model.busy, !submitting, !failed, model.foreground, scope == refresh,
                          model.directory?.primary.device == refresh.owner,
                          model.directory?.primary.path == directory.primary.path else { return }
                    model.submit(.api(refresh.path, input), returning: Receipt.self) { _ in }
                    submitting = model.busy
                }
                .id(refresh.owner + request.id)
                .disabled(submitting || failed || model.busy)
            }
        }
        .task(id: refresh) {
            guard refresh.active else { requests = []; failed = false; submitting = false; return }
            guard !refresh.busy else { return }
            // The Devices tab can remain mounted under the pairing sheet.
            // Observe changes made there even when this list was initially empty.
            while !Task.isCancelled {
                do {
                    let list = try await model.read(RestoreRequest.List.self, at: refresh.path)
                    guard !Task.isCancelled, scope == refresh else { return }
                    requests = list.requests.filter { refresh.target == nil || $0.id == refresh.target }
                    failed = false
                } catch is CancellationError {
                    return
                } catch {
                    guard !Task.isCancelled, scope == refresh else { return }
                    failed = true
                }
                submitting = false
                let pending = requests.contains { $0.state != "complete" }
                do { try await Task.sleep(for: .seconds(pending ? 2 : 5)) } catch { return }
            }
        }
    }
}

private struct RestoreCard: View {
    let directory: ChatDirectory
    let request: RestoreRequest
    let submit: (ChatInput) -> Void
    @State private var previous: String?
    @State private var rooms = Set<String>()
    @State private var confirming = false
    @State private var stopping = false
    private var owner: String { directory.primary.device }

    private func deviceLabel(_ device: String) -> String {
        let name = directory.status.devices.first { $0.id == device }?.title ?? String(localized: "Device")
        let peers = directory.status.devices.filter { $0.id != device }
        let digits = (min(8, device.count)...device.count).first { count in
            !peers.contains { $0.id.prefix(count) == device.prefix(count) }
        } ?? device.count
        return name + " · " + String(device.prefix(digits))
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Label("Restore identity", systemImage: "arrow.triangle.2.circlepath").font(.headline)
            Text(verbatim: deviceLabel(request.replacement)).font(.subheadline)
            if request.state == "choose" {
                if request.reason == nil && request.options.isEmpty {
                    Text("No previous offline device is available.").foregroundStyle(Color.muted)
                } else if request.reason == nil {
                    choices
                }
                Button("Keep as a new device") { dismissRequest() }.buttonStyle(SecondaryButtonStyle())
            } else {
                if let old = request.previous {
                    Text(verbatim: deviceLabel(old) + " → " + deviceLabel(request.replacement)).font(.subheadline)
                }
                if request.state == "complete" {
                    Text("Device replaced. Existing messages keep their original authors.")
                    Button("Dismiss recovery notice") { dismissRequest() }.buttonStyle(SecondaryButtonStyle())
                } else {
                    if request.state == "waiting" && request.reason == nil {
                        Text("Keep both devices online while the selected chats reconnect.")
                    }
                    ForEach(request.chats) { room in
                        Label { Text(verbatim: room.name) } icon: {
                            Image(systemName: room.state == "complete" ? "checkmark.circle" :
                                    room.state == "attention" ? "exclamationmark.triangle" : "clock")
                        }
                    }
                    if let previous = request.previous {
                        Button("Stop recovery", role: .destructive) { stopping = true }
                            .buttonStyle(SecondaryButtonStyle())
                            .confirmationDialog("Stop recovery?", isPresented: $stopping, titleVisibility: .visible) {
                                Button("Stop recovery", role: .destructive) {
                                    submit(ChatInput(device: owner, replacement: request.replacement, previous: previous, stop: true))
                                }
                                Button("Cancel", role: .cancel) {}
                            } message: {
                                Text("This stops the remaining steps. Existing access, shared history and completed removals will not be undone.")
                            }
                    }
                }
            }
            if let reason = request.reason {
                Text(message(reason)).foregroundStyle(Color.muted)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(16).background(Color.panel, in: RoundedRectangle(cornerRadius: 18))
        .onChange(of: request) { before, after in
            confirming = false
            if before.previous != after.previous || before.state != after.state { stopping = false }
            guard let previous else { return }
            let selected = after.options.first { $0.id == previous }
            if selected == nil { self.previous = nil }
            rooms.formIntersection(selected?.chats.map(\.id) ?? [])
        }
        .confirmationDialog("Replace the previous device?", isPresented: $confirming, titleVisibility: .visible) {
            if let previous, let input = request.approval(owner: owner, previous: previous, rooms: rooms) {
                Button("Confirm replacement", role: .destructive) { submit(input) }
            }
            Button("Cancel", role: .cancel) {}
        } message: {
            if let previous {
                Text(verbatim: deviceLabel(previous) + " → " + deviceLabel(request.replacement) + "\n" +
                     String(localized: "The old device loses access to All Devices and the selected chats. Unselected chats stay unchanged."))
            }
        }
    }

    @ViewBuilder private var choices: some View {
        Text("Which offline device should this replace?").font(.subheadline.weight(.semibold))
        ForEach(request.options) { option in
            row(option.device == previous, deviceLabel(option.device), multiple: false) {
                guard previous != option.device else { return }
                previous = option.device
                rooms.removeAll()
            }
        }
        if let previous, let option = request.options.first(where: { $0.device == previous }) {
            Divider()
            if !option.chats.isEmpty {
                Text("Choose chats to restore").font(.headline)
                Text("Selected chats include their available messages, photos and files. Your history choice for All Devices stays the same.")
                    .font(.subheadline).foregroundStyle(Color.muted)
                ForEach(option.chats) { room in
                    let duplicate = option.chats.contains { $0.id != room.id && $0.name == room.name }
                    row(rooms.contains(room.id), duplicate ? room.name + " · " + room.id : room.name, multiple: true) {
                        if !rooms.insert(room.id).inserted { rooms.remove(room.id) }
                    }
                }
            }
            Text("The old device loses access to All Devices and the selected chats. Unselected chats stay unchanged.")
                .font(.footnote).foregroundStyle(Color.muted)
            Button("Replace device") { confirming = true }.buttonStyle(PrimaryButtonStyle())
        }
    }

    private func row(_ selected: Bool, _ title: String, multiple: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack {
                Text(verbatim: title).multilineTextAlignment(.leading)
                Spacer()
                Image(systemName: multiple ? (selected ? "checkmark.square.fill" : "square")
                      : (selected ? "checkmark.circle.fill" : "circle"))
                    .foregroundStyle(selected ? Color.hop : Color.muted)
            }.frame(minHeight: 44).contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityAddTraits(selected ? .isSelected : [])
    }

    private func dismissRequest() {
        submit(ChatInput(device: owner, replacement: request.replacement, dismiss: true))
    }

    private func message(_ reason: String) -> LocalizedStringKey {
        switch reason {
        case "replacement_offline": return "Open KiteHop on the new device to continue."
        case "previous_online": return "The previous device is online. Replacement is paused."
        case "storage": return "Check local storage. Recovery will retry."
        default: return "A membership changed. Check your devices and chats before continuing."
        }
    }
}
