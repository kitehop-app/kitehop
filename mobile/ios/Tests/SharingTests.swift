import XCTest
import UniformTypeIdentifiers
import Intents
@testable import KiteHopSample

final class SharingTests: XCTestCase {
    private func peer(_ id: String) -> Peer {
        Peer(id: id, name: id, originalName: nil, online: false, current: true, removed: false)
    }

    private func directory(dissolved: Bool = false, member: String = "one", identity: String = "self",
                           canDissolve: Bool = true) throws -> ChatDirectory {
        let data = Data("""
        {"chats":[{"id":"all","name":"all","primary":true,"device":"\(identity)","grouped":true,"pending":false},
         {"id":"room","name":"Home","primary":false,"device":"here","grouped":true,"pending":false,
          "dissolved":\(dissolved),"can_dissolve":\(canDissolve && !dissolved)}]}
        """.utf8)
        let chats = try JSONDecoder.mobile().decode(ChatDirectory.List.self, from: data).chats
        let status = DeviceStatus(id: identity, devices: [peer(identity), peer("two")], removed: false, preferences: nil)
        var result = try ChatDirectory(chats: chats, status: status)
        result.otherStatus["room"] = DeviceStatus(id: "here", devices: [peer("here"), peer(member)],
                                                   removed: false, preferences: nil)
        return result
    }

    private func container() throws -> URL {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: false)
        addTeardownBlock { try? FileManager.default.removeItem(at: root) }
        return root
    }

    func testChatActionsBindDeviceAndReadOnlyHistory() throws {
        let directory = try directory()
        let chat = try XCTUnwrap(directory.chat("room"))
        XCTAssertTrue(directory.removals(for: directory.primary).isEmpty)
        XCTAssertEqual(directory.removals(for: chat), [.leave, .dissolve])
        let dissolve = ChatRemoval(chat: chat, action: .dissolve)
        guard case let .api(path, body) = dissolve.request(in: directory) else { return XCTFail() }
        XCTAssertEqual(path, "/chats/room/dissolve")
        XCTAssertEqual(body?.device, "here")
        XCTAssertNil(dissolve.request(in: try self.directory(canDissolve: false)))
        let archived = try self.directory(dissolved: true)
        let closed = try XCTUnwrap(archived.chat("room"))
        XCTAssertNil(dissolve.request(in: archived))
        XCTAssertFalse(archived.canManage(closed))
        XCTAssertFalse(archived.canAdd(to: closed, removed: false))
        XCTAssertTrue(archived.invitationChoices(for: nil).isEmpty)
        XCTAssertTrue(archived.visibleChat(closed))
        XCTAssertEqual(HistoryRequest(directory: archived, scope: "room", pages: 2).chats, [closed])
        XCTAssertEqual(archived.removals(for: closed), [.delete])
        let cleanup = ChatRemoval(chat: closed, action: .delete)
        XCTAssertNil(cleanup.request(in: directory))
        guard case let .api(cleanupPath, _) = cleanup.request(in: archived) else { return XCTFail() }
        XCTAssertEqual(cleanupPath, "/chats/room/leave")
    }

    @MainActor func testStaleDetailsAndInvitationCloseButHistoryRemains() throws {
        let active = try directory()
        let chat = try XCTUnwrap(active.chat("room"))
        let loader = HistoryLoader()
        loader.begin(HistoryRequest(directory: active, scope: chat.id, pages: 1))
        let message = Message(id: "file", timeMs: 0, author: "one", text: nil, file: "report.pdf")
        let item = HistoryItem(chat: chat, message: message, author: "one", file: nil)
        loader.apply(HistoryBatch(items: [item]))
        loader.selected = item
        let archived = try directory(dissolved: true)
        loader.begin(HistoryRequest(directory: archived, scope: chat.id, pages: 1))
        XCTAssertNil(loader.selected)
        XCTAssertEqual(loader.batch.items.map(\.id), [item.id])
        let nav = Navigation()
        nav.stack = [.conversation("room"), .members("room"), .invite("room", nil)]
        nav.reconcile(with: archived)
        XCTAssertEqual(nav.stack, [.conversation("room"), .members("room")])
        nav.reconcile(with: try ChatDirectory(chats: [archived.primary], status: archived.status))
        XCTAssertTrue(nav.stack.isEmpty)
    }

    @MainActor func testSuggestionsContainOnlyPresentationData() throws {
        let book = try directory()
        let target = try XCTUnwrap(book.shareTargets.last)
        let interaction = ShareSuggestions.interaction(for: target)
        let intent = try XCTUnwrap(interaction.intent as? INSendMessageIntent)
        XCTAssertEqual(intent.conversationIdentifier, target.id)
        XCTAssertEqual(interaction.groupIdentifier, target.id)
        XCTAssertEqual(intent.speakableGroupName?.spokenPhrase, "Home")
        XCTAssertNil(intent.content)
        XCTAssertNil(intent.sender)
        XCTAssertTrue(intent.recipients?.isEmpty ?? true)
        XCTAssertTrue(intent.attachments?.isEmpty ?? true)
        XCTAssertEqual(book.destination(for: target.id)?.id, "room")
        var incomplete = book
        incomplete.otherStatus.removeAll()
        XCTAssertEqual(incomplete.shareSnapshot.missing, [target.route.room])
        XCTAssertNil(incomplete.destination(for: target.id))
        XCTAssertNil(try directory(member: "other").destination(for: target.id))
        XCTAssertNil(try directory(identity: "replaced").destination(for: target.id))
        XCTAssertNil(try directory(dissolved: true).destination(for: target.id))
        let archived = try directory(dissolved: true)
        XCTAssertEqual(archived.shareTargets.map(\.id), [book.shareTargets[0].id])
        let folder = try ShareQueue(container: container())
        try folder.publish(book.shareTargets)
        try folder.publish(archived.shareTargets)
        XCTAssertFalse(try folder.targets().contains(target))
        XCTAssertThrowsError(try folder.enqueue(.text("closed"), for: target))
    }

    func testPublishClaimAndNoReplayAfterIndeterminateWrite() throws {
        let root = try container()
        let queue = try ShareQueue(container: root)
        let book = try directory()
        let target = try XCTUnwrap(book.shareTargets.last)
        try queue.publish(book.shareTargets)
        let extensionQueue = try ShareQueue(container: root)
        try extensionQueue.enqueue(.text("one"), for: target)
        let entry = try XCTUnwrap(queue.entries().first)
        XCTAssertThrowsError(try queue.deliver(entry, directory: directory(dissolved: true)) { _ in
            XCTFail("Delivered to another chat"); return Data()
        })
        var attempts = 0
        XCTAssertThrowsError(try queue.deliver(entry, directory: book) { request in
            attempts += 1
            guard case let .api(path, content) = request else { XCTFail(); return Data() }
            XCTAssertEqual(path, "/chats/room/messages")
            XCTAssertEqual(content?.text, "one")
            throw DeviceStore.Failure.operation
        })
        let reopened = try ShareQueue(container: root)
        let held = try XCTUnwrap(reopened.entries().first)
        XCTAssertTrue(held.sending)
        for record in [entry, held] {
            XCTAssertThrowsError(try reopened.deliver(record, directory: book) { _ in attempts += 1; return Data() })
        }
        XCTAssertEqual(attempts, 1)
        try reopened.finish(held)
        try queue.publish(directory(member: "two").shareTargets)
        XCTAssertThrowsError(try extensionQueue.enqueue(.text("stale"), for: target))
        XCTAssertTrue(try queue.entries().isEmpty)
    }

    func testInvalidAndPartialInputNeverVisible() throws {
        let root = try container()
        let queue = try ShareQueue(container: root)
        let target = try XCTUnwrap(directory().shareTargets.last)
        try queue.publish([target])
        XCTAssertThrowsError(try queue.enqueue(.text(" \n "), for: target))
        XCTAssertThrowsError(try queue.enqueue(.text(String(repeating: "👍", count: 300000)), for: target))
        XCTAssertThrowsError(try queue.enqueue(.file(root), for: target))
        let link = root.appendingPathComponent("link")
        let file = root.appendingPathComponent("item")
        try Data([1, 2]).write(to: file)
        try FileManager.default.createSymbolicLink(at: link, withDestinationURL: file)
        XCTAssertThrowsError(try queue.enqueue(.file(link), for: target))
        XCTAssertTrue(try queue.entries().isEmpty)
    }

    func testFileProviderCopiesTemporaryRepresentationBeforeReturn() async throws {
        let root = try container()
        let queue = try ShareQueue(container: root)
        let book = try directory()
        let target = try XCTUnwrap(book.shareTargets.last)
        try queue.publish([target])
        for type in [UTType.pdf, .png, .zip, .json, .xml, .html, .rtf, .plainText] {
            let url = root.appendingPathComponent("test." + (type.preferredFilenameExtension ?? "bin"))
            let content = Data(type.identifier.utf8)
            try content.write(to: url)
            let provider = NSItemProvider()
            provider.registerFileRepresentation(forTypeIdentifier: type.identifier, fileOptions: [], visibility: .all) { receive in
                receive(url, false, nil)
                return nil
            }
            let item = try XCTUnwrap(ShareImport.item(provider))
            try await ShareImport.stage(item, from: provider, in: queue, for: target)
            try FileManager.default.removeItem(at: url)
            let entry = try XCTUnwrap(queue.entries().first)
            try queue.deliver(entry, directory: book) { request in
                guard case let .sendFile(chat, copy, _) = request else { XCTFail(); return Data() }
                XCTAssertEqual(chat, "room")
                XCTAssertEqual(try Data(contentsOf: copy), content)
                return Data(#"{"id":"receipt"}"#.utf8)
            }
            XCTAssertTrue(try queue.entries().isEmpty)
        }
    }

    func testTemporaryRepresentationsNeedNoScopeButPathsCannotGrantAccess() throws {
        let temporary = try container().appendingPathComponent("note.txt")
        try Data("note".utf8).write(to: temporary)
        XCTAssertTrue(ShareImport.acceptsFile(temporary, raw: false, scoped: false))
        XCTAssertTrue(ShareImport.acceptsFile(temporary, raw: true, scoped: false))
        let external = URL(fileURLWithPath: "/provider/document.txt")
        XCTAssertFalse(ShareImport.acceptsFile(external, raw: false, scoped: false))
        XCTAssertFalse(ShareImport.acceptsFile(external, raw: true, scoped: true))
        XCTAssertTrue(ShareImport.acceptsFile(external, raw: false, scoped: true))
        let privateFile = URL(fileURLWithPath: NSHomeDirectory()).appendingPathComponent("Library/secret")
        XCTAssertFalse(ShareImport.acceptsFile(privateFile, raw: false, scoped: true))
    }

    @MainActor func testBusyTargetDoesNotHideRecoveryOrBlockOtherDeliveries() async throws {
        let queue = try ShareQueue(container: container())
        let inbox = ShareInbox(queue: queue)
        let book = try directory()
        try queue.publish(book.shareTargets)
        let home = try XCTUnwrap(book.shareTargets.last)
        let all = try XCTUnwrap(book.shareTargets.first)
        try queue.enqueue(.text("ambiguous"), for: home)
        let interrupted = try queue.claim(XCTUnwrap(queue.entries().first))
        let busy = try queue.enqueue(.text("busy"), for: home)
        let other = try queue.enqueue(.text("healthy"), for: all)
        var visited: Set<UUID> = []
        try await inbox.scan(book.shareSnapshot, isCurrent: { true }, publish: { _ in }, discarded: { XCTFail() }) {
            folder, entry, _ in
            visited.insert(entry.id)
            XCTAssertEqual(inbox.unresolved, interrupted)
            if entry.id == busy { throw ShareQueue.Failure.unavailable }
            try folder.deliver(entry, directory: book) { _ in Data(#"{"id":"receipt"}"#.utf8) }
        }
        XCTAssertEqual(visited, [busy, other])
        XCTAssertEqual(inbox.unresolved, interrupted)
        try await inbox.scan(book.shareSnapshot, isCurrent: { true }, publish: { _ in
            // Discard after the mailbox read, before its entries are processed.
            do { try inbox.discard() } catch { XCTFail("Discard failed") }
        }, discarded: { XCTFail() }) { _, entry, _ in
            XCTAssertEqual(entry.id, busy)
        }
        XCTAssertNil(inbox.unresolved)
        XCTAssertEqual(try queue.entries().map(\.id), [busy])
    }

    @MainActor func testFailedShareDefersOnlyItsOwnChatForOneScan() async throws {
        let queue = try ShareQueue(container: container())
        let inbox = ShareInbox(queue: queue)
        let book = try directory()
        try queue.publish(book.shareTargets)
        let home = try XCTUnwrap(book.shareTargets.last)
        let all = try XCTUnwrap(book.shareTargets.first)
        for target in [home, home, all] { try queue.enqueue(.text("test"), for: target) }
        var attempts: [UUID] = []
        try await inbox.scan(book.shareSnapshot, isCurrent: { true }, publish: { _ in }, discarded: { XCTFail() }) {
            folder, entry, target in
            attempts.append(entry.id)
            if target == home {
                _ = try folder.claim(entry)
                throw ShareQueue.Failure.unavailable
            }
            try folder.deliver(entry, directory: book) { _ in Data(#"{"id":"receipt"}"#.utf8) }
        }
        XCTAssertEqual(attempts.count, 2)
        let claim = try XCTUnwrap(queue.entries().first(where: { $0.sending }))
        XCTAssertTrue(attempts.contains(claim.id))
        try await inbox.scan(book.shareSnapshot, isCurrent: { true }, publish: { _ in }, discarded: { XCTFail() }) {
            folder, entry, target in
            XCTAssertEqual(target, home)
            XCTAssertFalse(attempts.contains(entry.id))
            try folder.deliver(entry, directory: book) { _ in Data(#"{"id":"receipt"}"#.utf8) }
        }
        XCTAssertEqual(inbox.unresolved, claim)
        XCTAssertEqual(try queue.entries(), [claim])
    }

    func testCancellationBeforeClaimLeavesShareReady() async throws {
        let queue = try ShareQueue(container: container())
        let book = try directory()
        try queue.publish(book.shareTargets)
        try queue.enqueue(.text("still ready"), for: XCTUnwrap(book.shareTargets.first))
        let entry = try XCTUnwrap(queue.entries().first)
        let attempt = Task {
            withUnsafeCurrentTask { $0?.cancel() }
            try queue.deliver(entry, directory: book) { _ in XCTFail("Sent after cancellation"); return Data() }
        }
        do { try await attempt.value; XCTFail("Expected cancellation") } catch is CancellationError {}
        XCTAssertEqual(try queue.entries(), [entry])
    }

    func testFileURLProvidersAreCopiedAsFilesAndNeverAsText() async throws {
        let root = try container()
        let queue = try ShareQueue(container: root)
        let target = try XCTUnwrap(directory().shareTargets.last)
        try queue.publish([target])
        let file = root.appendingPathComponent("example.txt")
        let bytes = Data("example".utf8)
        try bytes.write(to: file)
        func bareURL(_ url: URL) -> NSItemProvider {
            let provider = NSItemProvider()
            provider.registerDataRepresentation(forTypeIdentifier: UTType.fileURL.identifier, visibility: .all) { receive in
                receive(url.dataRepresentation, nil)
                return nil
            }
            return provider
        }
        for provider in [NSItemProvider(object: file as NSURL), bareURL(file),
                         NSItemProvider(item: file as NSURL, typeIdentifier: UTType.fileURL.identifier)] {
            let type = try XCTUnwrap(ShareImport.item(provider))
            try await ShareImport.stage(type, from: provider, in: queue, for: target)
            let entry = try XCTUnwrap(queue.entries().first)
            guard case let .file(copy) = try queue.payload(entry) else { return XCTFail() }
            XCTAssertEqual(copy.lastPathComponent, file.lastPathComponent)
            XCTAssertEqual(try Data(contentsOf: copy), bytes)
            XCTAssertThrowsError(try queue.enqueue(.file(copy), for: target))
            try queue.finish(entry)
        }
        let support = try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                                    appropriateFor: nil, create: true)
        let privateCopy = support.appendingPathComponent(UUID().uuidString)
        try bytes.write(to: privateCopy)
        defer { try? FileManager.default.removeItem(at: privateCopy) }
        for source in [bareURL(privateCopy), NSItemProvider(object: privateCopy as NSURL)] {
            do {
                try await ShareImport.stage(.fileURL, from: source, in: queue, for: target)
                XCTFail("A provider may not nominate an app-private file")
            } catch ShareQueue.Failure.invalidItem {}
        }
        let remote = bareURL(try XCTUnwrap(URL(string: "https://example.test/fake")))
        do {
            try await ShareImport.stage(.fileURL, from: remote, in: queue, for: target)
            XCTFail("A mislabeled remote URL was accepted as a file")
        } catch ShareQueue.Failure.invalidItem {}
        XCTAssertTrue(try queue.entries().isEmpty)
    }

    @MainActor func testIncompleteSnapshotDeliversHealthyTargetsWithoutRetiringOthers() async throws {
        let queue = try ShareQueue(container: container())
        let inbox = ShareInbox(queue: queue)
        var book = try directory()
        let original = book.shareTargets
        try queue.publish(original)
        let home = try XCTUnwrap(original.last)
        let all = try XCTUnwrap(original.first)
        try queue.enqueue(.text("home"), for: home)
        try queue.enqueue(.text("all"), for: all)
        book.otherStatus.removeAll()
        try await inbox.scan(book.shareSnapshot, isCurrent: { true }, publish: {
            XCTAssertEqual($0, original)
        }, discarded: { XCTFail("Dropped an unverified chat") }) { folder, entry, target in
            XCTAssertEqual(target, all)
            try folder.deliver(entry, directory: book) { _ in Data(#"{"id":"sent"}"#.utf8) }
        }
        XCTAssertEqual(try queue.entries().map(\.target), [home.id])
        XCTAssertEqual(try queue.targets(), original)
        let changed = try directory(member: "new")
        var discarded = false
        try await inbox.scan(changed.shareSnapshot, isCurrent: { true }, publish: {
            XCTAssertEqual($0, changed.shareTargets)
        }, discarded: { discarded = true }) { _, _, _ in XCTFail("Sent to a changed audience") }
        XCTAssertTrue(discarded)
        XCTAssertTrue(try queue.entries().isEmpty)
    }

    @MainActor func testScansCannotStealLiveClaimOrDropInterruptedDelivery() async throws {
        let queue = try ShareQueue(container: container())
        let inbox = ShareInbox(queue: queue)
        let book = try directory()
        let closed = try directory(dissolved: true)
        let target = try XCTUnwrap(book.shareTargets.last)
        try queue.publish([target])
        try queue.enqueue(.text("one attempt"), for: target)
        func check(_ current: ChatDirectory) async throws {
            try await inbox.scan(current.shareSnapshot, isCurrent: { true }, publish: { _ in },
                                 discarded: { XCTFail("Cleared an ambiguous send as unsent") }) { _, _, _ in
                XCTFail("Sent twice")
            }
        }
        try await inbox.scan(book.shareSnapshot, isCurrent: { true }, publish: { _ in },
                             discarded: { XCTFail() }) { folder, entry, _ in
            let claim = try folder.claim(entry)
            try await check(book)
            try await check(closed)
            XCTAssertNil(inbox.unresolved)
            XCTAssertEqual(try folder.entries(), [claim])
        }
        try await check(closed)
        let item = try XCTUnwrap(inbox.unresolved)
        XCTAssertTrue(try XCTUnwrap(closed.reviewChat(for: item.route)).isDissolved)
        guard case let .text(content) = try await inbox.recover(item) else { return XCTFail() }
        XCTAssertEqual(content, "one attempt")
        let changed = try directory(member: "new")
        try await check(changed)
        XCTAssertEqual(inbox.unresolved, item)
        let replaced = try directory(identity: "another")
        try await check(replaced)
        XCTAssertNil(inbox.unresolved)
        XCTAssertTrue(try queue.entries().isEmpty)
    }

    func testShareDeclarationsAndSingleAttachmentActivation() throws {
        let app = Bundle.main
        let types = app.object(forInfoDictionaryKey: "NSUserActivityTypes") as? [String]
        XCTAssertTrue(types?.contains("INSendMessageIntent") == true)
        let plugIns = try XCTUnwrap(app.builtInPlugInsURL)
        let host = try XCTUnwrap(Bundle(url: plugIns.appendingPathComponent("KiteHopShare.appex")))
        let info = try XCTUnwrap(host.object(forInfoDictionaryKey: "NSExtension") as? [String: Any])
        let attributes = try XCTUnwrap(info["NSExtensionAttributes"] as? [String: Any])
        XCTAssertEqual(attributes["IntentsSupported"] as? [String], ["INSendMessageIntent"])
        let predicate = NSPredicate(format: try XCTUnwrap(attributes["NSExtensionActivationRule"] as? String))
        func visible(_ types: [UTType]) -> Bool {
            predicate.evaluate(with: ["extensionItems": [["attachments": types.map {
                ["registeredTypeIdentifiers": [$0.identifier]]
            }]]])
        }
        for type in [UTType.pdf, .png, .fileURL, .utf8PlainText, .url] { XCTAssertTrue(visible([type])) }
        XCTAssertFalse(visible([.url, .utf8PlainText]))
        XCTAssertFalse(visible([.png, .utf8PlainText]))
    }

    @MainActor func testUnknownEntriesCannotBlockOrRedirectOtherShares() async throws {
        let root = try container()
        let queue = try ShareQueue(container: root)
        let inbox = ShareInbox(queue: queue)
        let book = try directory()
        let home = try XCTUnwrap(book.shareTargets.last)
        try queue.publish([home])
        try queue.enqueue(.text("valid"), for: home)
        let shares = root.appendingPathComponent("Shares")
        try Data("old index".utf8).write(to: shares.appendingPathComponent("targets.json"))
        var damaged: [URL] = []
        for suffix in ["ready", "sending"] {
            let item = shares.appendingPathComponent(UUID().uuidString + "." + suffix)
            try FileManager.default.createDirectory(at: item, withIntermediateDirectories: false)
            let payload = item.appendingPathComponent("text")
            damaged.append(payload)
            try Data("preserve".utf8).write(to: payload)
            try Data(home.id.utf8).write(to: item.appendingPathComponent("target"))
        }
        var sent: [String] = []
        try await inbox.scan(book.shareSnapshot, isCurrent: { true }, publish: {
            XCTAssertEqual($0, book.shareTargets)
        }, discarded: { XCTFail("An unidentified item was deleted") }) { folder, entry, target in
            XCTAssertEqual(target, home)
            try folder.deliver(entry, directory: book) { request in
                guard case let .api(_, content) = request else { XCTFail(); return Data() }
                sent.append(content?.text ?? "")
                return Data(#"{"id":"receipt"}"#.utf8)
            }
        }
        XCTAssertEqual(sent, ["valid"])
        for file in damaged { XCTAssertEqual(try Data(contentsOf: file), Data("preserve".utf8)) }
        XCTAssertEqual(try queue.targets(), book.shareTargets)
    }

    func testURLAndTextProviders() async throws {
        let queue = try ShareQueue(container: container())
        let target = try XCTUnwrap(directory().shareTargets.last)
        try queue.publish([target])
        let url = try XCTUnwrap(URL(string: "https://example.test/book"))
        let plain = NSItemProvider(item: "hello" as NSString, typeIdentifier: UTType.plainText.identifier)
        let mixed = NSItemProvider(item: "hello" as NSString, typeIdentifier: UTType.plainText.identifier)
        mixed.registerObject("hello" as NSString, visibility: .all)
        let providers = [(NSItemProvider(object: url as NSURL), url.absoluteString),
                         (NSItemProvider(object: "hello" as NSString), "hello"), (plain, "hello"), (mixed, "hello")]
        for (provider, expected) in providers {
            let item = try XCTUnwrap(ShareImport.item(provider))
            try await ShareImport.stage(item, from: provider, in: queue, for: target)
            let entry = try XCTUnwrap(queue.entries().first)
            guard case let .text(text) = try queue.payload(entry) else { return XCTFail() }
            XCTAssertEqual(text, expected)
            try queue.finish(entry)
        }
    }
}
