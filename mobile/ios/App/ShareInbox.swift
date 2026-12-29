import SwiftUI

// Read a shared item only after resolving an exact audience in the live store.
// Keep the claim on an ambiguous response, even across process restarts.
extension ShareQueue {
    func deliver(_ entry: Entry, directory: ChatDirectory, send: (DeviceRequest) throws -> Data) throws {
        guard let chat = directory.destination(for: entry.target),
              directory.shareTarget(for: chat)?.route == entry.route else { throw Failure.targetChanged }
        try Task.checkCancellation()
        let claimed = try claim(entry)
        let request: DeviceRequest
        switch try payload(claimed) {
        case .text(let value): request = .api(chat.path + "/messages", ChatInput(text: value))
        case .file(let url): request = .sendFile(chat: chat.id, file: url, caption: "")
        }
        let result = try JSONDecoder.mobile().decode(Receipt.self, from: send(request))
        guard let id = result.id, !id.isEmpty else { throw Failure.invalidItem }
        try finish(claimed)
    }
}

private actor ShareMailbox {
    private var queue: ShareQueue?
    private var current: [ShareTarget]?

    init(queue: ShareQueue?) { self.queue = queue }

    func update(_ snapshot: ShareSnapshot) throws -> (ShareQueue, [ShareTarget], [ShareQueue.Entry]) {
        let folder = try queue ?? ShareQueue.current()
        queue = folder
        let previous = try current ?? folder.targets()
        let visible = snapshot.published(previous: previous)
        if current != visible {
            try folder.publish(visible)
            current = visible
        }
        return (folder, visible, try folder.entries())
    }
}

@MainActor
final class ShareInbox: ObservableObject {
    private let mailbox: ShareMailbox
    @Published private(set) var unresolved: ShareQueue.Entry?
    private var folder: ShareQueue?
    private var scanning = false

    init(queue: ShareQueue? = nil) { mailbox = ShareMailbox(queue: queue) }

    func watch(model: SampleModel) async {
        while !Task.isCancelled {
            if let directory = model.directory, model.status?.id == directory.status.id {
                do {
                    let snapshot = directory.shareSnapshot
                    try await scan(snapshot, isCurrent: {
                        model.status?.id == directory.status.id && model.directory?.shareSnapshot == snapshot
                    }, publish: ShareSuggestions.reconcile, discarded: {
                        model.actionError = "A shared item was discarded because the chat or its members changed."
                    }) { queue, entry, target in
                        guard !model.busy else { return }
                        _ = try await model.data(.deliverShare(queue, entry))
                        ShareSuggestions.sent(target)
                    }
                } catch is CancellationError { return }
                catch {
                    // A device may lock between the protected container read and app suspend.
                    // The next foreground pass can reopen it without sending any claimed item.
                }
            }
            do { try await Task.sleep(for: .seconds(2)) } catch { return }
        }
    }

    func scan(_ snapshot: ShareSnapshot, isCurrent: () -> Bool, publish: ([ShareTarget]) -> Void,
              discarded: () -> Void, deliver: (ShareQueue, ShareQueue.Entry, ShareTarget) async throws -> Void) async throws {
        // A restarted SwiftUI task can arrive while the previous device write
        // is still running. Hold this lease through the entire awaited send.
        guard !scanning else { return }
        scanning = true
        defer { scanning = false }
        let previous = unresolved
        let (queue, visible, entries) = try await mailbox.update(snapshot)
        try Task.checkCancellation()
        guard isCurrent() else { return }
        folder = queue
        publish(visible)
        // An interrupted delivery may already have succeeded. Publish it
        // before awaiting any sends, unless discarded during the snapshot.
        if unresolved == previous {
            let review = entries.first { $0.sending && $0.route.owner == snapshot.owner }
            if review != unresolved { unresolved = review }
        }
        var deferredRooms = Set<String>()
        for entry in entries {
            try Task.checkCancellation()
            guard isCurrent() else { return }
            if entry.route.owner != snapshot.owner {
                try queue.finish(entry)
            } else if entry.sending || deferredRooms.contains(entry.route.room) {
                continue
            } else if let target = snapshot.targets.first(where: { $0.route == entry.route }) {
                do {
                    try await deliver(queue, entry, target)
                } catch is CancellationError {
                    throw CancellationError()
                } catch {
                    // The next scheduled scan sees the durable ready/claimed
                    // state. Do not let later sends to the same chat overtake it.
                    deferredRooms.insert(entry.route.room)
                }
            } else if !snapshot.missing.contains(entry.route.room) {
                try queue.finish(entry)
                discarded()
            }
        }
    }

    func recover(_ entry: ShareQueue.Entry) async throws -> ShareQueue.Payload {
        guard let folder, entry == unresolved else { throw ShareQueue.Failure.unavailable }
        return try await Task.detached { try folder.payload(entry) }.value
    }

    func discard() throws {
        if let unresolved, let folder { try folder.finish(unresolved) }
        unresolved = nil
    }
}

struct ShareReview: View {
    @ObservedObject var inbox: ShareInbox
    @EnvironmentObject private var model: SampleModel
    @EnvironmentObject private var nav: Navigation
    @State private var confirm = false
    @State private var copy: (UUID, ShareQueue.Payload)?

    var body: some View {
        if let item = inbox.unresolved, let directory = model.directory, model.status?.id == directory.status.id,
           directory.shareOwner == item.route.owner {
            let chat = directory.reviewChat(for: item.route)
            Panel {
                VStack(alignment: .leading, spacing: 10) {
                    Label("Check shared item", systemImage: "exclamationmark.triangle").font(.headline)
                    Group {
                        if let chat {
                            Text("Check “\(chat.title)” before sharing again. KiteHop couldn’t confirm delivery and won’t resend automatically.")
                        } else {
                            Text("This item may have been sent. Save or discard the local copy. KiteHop won’t send it again.")
                        }
                    }.font(.subheadline).foregroundStyle(Color.muted)
                    HStack {
                        if let chat { Button("View Chat") { nav.open(chat) }.buttonStyle(SecondaryButtonStyle()) }
                        if let (id, copy) = copy, id == item.id {
                            switch copy {
                            case .file(let url):
                                ShareLink(item: url) { Label("Save or Share", systemImage: "square.and.arrow.up") }
                                    .labelStyle(.iconOnly).buttonStyle(SecondaryButtonStyle())
                            case .text(let value):
                                ShareLink(item: value) { Label("Save or Share", systemImage: "square.and.arrow.up") }
                                    .labelStyle(.iconOnly).buttonStyle(SecondaryButtonStyle())
                            }
                        }
                        Spacer()
                        Button(role: .destructive) { confirm = true } label: {
                            Label("Discard", systemImage: "trash").labelStyle(.iconOnly)
                        }.buttonStyle(SecondaryButtonStyle())
                    }
                }.padding(.vertical, 14)
            }
            .task(id: item.id) {
                copy = nil
                let value = try? await inbox.recover(item)
                if !Task.isCancelled, let value { copy = (item.id, value) }
            }
            .onDisappear { copy = nil; confirm = false }
            .confirmationDialog("Discard the pending copy?", isPresented: $confirm, titleVisibility: .visible) {
                Button("Discard", role: .destructive) {
                    guard inbox.unresolved == item else { return }
                    do { try inbox.discard() } catch { model.actionError = "Couldn’t remove the pending copy." }
                }
                Button("Cancel", role: .cancel) {}
            }
        }
    }
}
