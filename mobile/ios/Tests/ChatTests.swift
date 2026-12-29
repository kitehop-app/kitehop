import XCTest
import UIKit
import Security
@testable import KiteHopSample

final class ChatTests: XCTestCase {
    private func isolatedDevice() -> DeviceStore {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        let service = "app.kitehop.chat.test." + UUID().uuidString
        let store = DeviceStore(directory: directory, keys: KeychainStore(service: service))
        addTeardownBlock {
            try? await store.close()
            try? FileManager.default.removeItem(at: directory)
            let query: [CFString: Any] = [kSecClass: kSecClassGenericPassword, kSecAttrService: service]
            SecItemDelete(query as CFDictionary)
        }
        return store
    }

    private func request<T: Decodable>(_ type: T.Type, _ store: DeviceStore, _ path: String,
                                       _ input: ChatInput? = nil) async throws -> T {
        let data = try await store.exchange(.api(path, input))
        return try JSONDecoder.mobile().decode(type, from: data)
    }

    func testPairingPollDefersOnlyBusyDirectory() throws {
        func failure(_ text: String) -> NSError {
            NSError(domain: "go", code: 1, userInfo: [NSLocalizedDescriptionKey: text])
        }
        XCTAssertNil(try DeviceStore.polledDirectory { throw failure("busy") })
        XCTAssertThrowsError(try DeviceStore.polledDirectory { throw failure("storage") })
        XCTAssertThrowsError(try DeviceStore.polledDirectory { throw CancellationError() })
    }

    func testDissolveKeepsLocalHistoryUntilExplicitDeletion() async throws {
        let store = isolatedDevice()
        _ = try await store.run(.open, peers: [])
        let chat = try await request(Chat.self, store, "/chats", ChatInput(name: "Archive", icon: "home", devices: []))
        let phrase = "Archive this"
        _ = try await request(Receipt.self, store, chat.path + "/messages", ChatInput(text: phrase))
        let file = try Attachment(name: "sample.txt")
        let content = Data("sample data".utf8)
        try content.write(to: file.url)
        _ = try await store.exchange(.sendFile(chat: chat.id, file: file.url, caption: ""))
        let original = try await store.poll(peers: [])
        XCTAssertEqual(original.directory?.chat(chat.id)?.canDissolve, true)
        let input = ChatInput(device: chat.device)
        _ = try await request(ChatRemoval.Result.self, store, chat.path + "/dissolve", input)
        try await store.close()
        let reopened = try await store.run(.open, peers: [])
        let directory = try XCTUnwrap(reopened.directory)
        let archived = try XCTUnwrap(directory.chat(chat.id))
        XCTAssertTrue(archived.isDissolved)
        XCTAssertTrue(directory.visibleChat(archived))
        XCTAssertNil(directory.shareTarget(for: archived))
        let matches = try await request(Page.self, store, HistoryFilter(query: phrase).path(chat: chat))
        XCTAssertEqual(matches.messages.first?.text, phrase)
        let files = try await request(FileState.List.self, store, chat.path + "/files")
        let local = try XCTUnwrap(files.files.first)
        XCTAssertTrue(local.complete)
        let exported = try Attachment(name: "export.txt")
        _ = try await store.exchange(.export(chat: chat.id, message: local.id, destination: exported.url))
        XCTAssertEqual(try Data(contentsOf: exported.url), content)
        do {
            _ = try await store.exchange(.api(chat.path + "/messages", ChatInput(text: "Must fail")))
            XCTFail("Wrote to a dissolved chat")
        } catch {}
        _ = try await request(ChatRemoval.Result.self, store, chat.path + "/leave", input)
        let final = try await store.poll(peers: [])
        XCTAssertNil(final.directory?.chat(chat.id))
        XCTAssertEqual(final.directory?.primary.id, directory.primary.id)
    }

    func testShareSheetDeliveryOnlyReachesSelectedChat() async throws {
        let store = isolatedDevice()
        _ = try await store.run(.open, peers: [])
        let first = try await request(Chat.self, store, "/chats", ChatInput(name: "Home", icon: "home", devices: []))
        let second = try await request(Chat.self, store, "/chats", ChatInput(name: "Office", icon: "book", devices: []))
        let update = try await store.poll(peers: [])
        let book = try XCTUnwrap(update.directory)
        let room = try XCTUnwrap(book.chat(first.id))
        let target = try XCTUnwrap(book.shareTarget(for: room))
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: root) }
        let folder = try ShareQueue(container: root)
        try folder.publish(book.shareTargets)
        try folder.enqueue(.text("A link"), for: target)
        let attachment = try Attachment(name: "report.pdf")
        try Data("PDF test".utf8).write(to: attachment.url)
        try folder.enqueue(.file(attachment.url), for: target)
        let entries = try folder.entries()
        XCTAssertEqual(entries.count, 2)
        for entry in entries {
            _ = try await store.exchange(.deliverShare(folder, entry))
            do {
                _ = try await store.exchange(.deliverShare(folder, entry))
                XCTFail("Delivered a completed entry twice")
            } catch {}
        }
        let page = try await request(Page.self, store, HistoryFilter().path(chat: first))
        XCTAssertEqual(page.messages.count, 2)
        XCTAssertEqual(page.messages.compactMap(\.file), ["report.pdf"])
        XCTAssertTrue(page.messages.contains { $0.text == "A link" })
        let other = try await request(Page.self, store, HistoryFilter().path(chat: second))
        XCTAssertTrue(other.messages.isEmpty)
        XCTAssertTrue(try folder.entries().isEmpty)
    }

    func testNativeChatIsolationAndPersistence() async throws {
        let store = isolatedDevice()
        let opened = try await store.run(.open, peers: [])
        let directory = try XCTUnwrap(opened.directory)
        let local = try XCTUnwrap(directory.local)
        let alias = directory.primary.path + "/alias"
        let _ = try await request(Receipt.self, store, alias, ChatInput(name: "Mobile", device: local.id))
        let first = try await request(Chat.self, store, "/chats", ChatInput(name: "Room", icon: "book", devices: []))
        let second = try await request(Chat.self, store, "/chats", ChatInput(name: "Other", icon: "home", devices: []))
        XCTAssertNotEqual(first.id, second.id)
        XCTAssertTrue(first.grouped)
        let phrase = "c++ ; a&b = 👋"
        let sent = try await request(Receipt.self, store, first.path + "/messages", ChatInput(text: phrase))
        let _ = try await request(Receipt.self, store, first.path + "/messages", ChatInput(text: "Second"))
        let recent = try await request(Page.self, store, HistoryFilter().path(chat: first, limit: 1))
        XCTAssertTrue(recent.more)
        let latest = try XCTUnwrap(recent.messages.first)
        let older = try await request(Page.self, store, HistoryFilter().path(chat: first, before: latest.id, limit: 1))
        XCTAssertFalse(older.more)
        XCTAssertEqual(older.messages.first?.id, sent.id)
        let other = try await request(Page.self, store, HistoryFilter().path(chat: second))
        XCTAssertTrue(other.messages.isEmpty)
        let copy = try Attachment(name: "report.txt")
        let content = Data("sample data".utf8)
        try content.write(to: copy.url)
        _ = try await store.exchange(.sendFile(chat: first.id, file: copy.url, caption: "File caption"))
        try await store.close()
        let reopened = try await store.run(.open, peers: [])
        XCTAssertEqual(reopened.directory?.chats.first?.id, directory.primary.id)
        XCTAssertEqual(reopened.directory?.chat(first.id)?.icon, "book")
        XCTAssertEqual(reopened.directory?.chat(first.id)?.lastMessage?.file, "report.txt")
        XCTAssertEqual(reopened.directory?.local?.title, "Mobile")
        XCTAssertEqual(reopened.directory?.local?.originalName, local.originalName)
        let matches = try await request(Page.self, store, HistoryFilter(query: phrase).path(chat: first))
        XCTAssertEqual(matches.messages.map(\.id), [try XCTUnwrap(sent.id)])
        let page = try await request(Page.self, store, HistoryFilter(category: .file).path(chat: first))
        XCTAssertEqual(page.messages.count, 1)
        let record = try XCTUnwrap(page.messages.first)
        let file = try Attachment(name: "report.txt")
        _ = try await store.exchange(.export(chat: first.id, message: record.id, destination: file.url))
        XCTAssertEqual(try Data(contentsOf: file.url), content)
        let wrong = try Attachment(name: "report.txt")
        do {
            _ = try await store.exchange(.export(chat: second.id, message: record.id, destination: wrong.url))
            XCTFail("Another chat exposed a file")
        } catch {
            XCTAssertFalse(FileManager.default.fileExists(atPath: wrong.url.path))
        }
        let _ = try await request(Receipt.self, store, alias, ChatInput(name: "", device: local.id))
        let restored = try await store.poll(peers: []).directory?.local
        XCTAssertEqual(restored?.title, local.title)
    }

    func testTimelineScopesAndLocalDay() async throws {
        let store = isolatedDevice()
        let opened = try await store.run(.open, peers: [])
        let directory = try XCTUnwrap(opened.directory)
        let primary = directory.primary
        XCTAssertTrue(HistoryRequest(directory: directory, scope: "missing", pages: 1).chats.isEmpty)
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = try XCTUnwrap(TimeZone(identifier: "America/New_York"))
        let day = try XCTUnwrap(calendar.date(from: DateComponents(year: 2026, month: 3, day: 8)))
        let path = HistoryFilter(category: .music, day: day).path(chat: primary, calendar: calendar)
        let parts = try XCTUnwrap(URLComponents(string: path)?.queryItems)
        let start = try XCTUnwrap(parts.first(where: { $0.name == "from" })?.value.flatMap(Int64.init))
        let end = try XCTUnwrap(parts.first(where: { $0.name == "to" })?.value.flatMap(Int64.init))
        XCTAssertEqual(end - start, 23 * 3_600_000)
        XCTAssertTrue(path.contains("kind=music"))
        let local = try XCTUnwrap(directory.local)
        XCTAssertNotNil(local.problem(with: "i\u{202e}Phone", among: []))
        XCTAssertNotNil(local.problem(with: String(repeating: "a", count: 25), among: []))
        let peer = Peer(id: "new", name: "ＰＣ", originalName: nil, online: false, current: true, removed: false)
        XCTAssertNotNil(local.problem(with: "pc", among: [peer]))
    }

    func testAttachmentNamesAndLifetime() throws {
        XCTAssertEqual(safeName("../folder\\read\u{202e}me.md"), "readme.md")
        for value in ["", ".", "..", ".\u{200b}.", "a/", "/..", "\\../.."] {
            let copy = try Attachment(name: value)
            XCTAssertEqual(copy.url.lastPathComponent, String(localized: "Attachment"))
        }
        var staged: Attachment? = try Attachment(name: "sample.txt")
        let url = try XCTUnwrap(staged?.url)
        try Data("test".utf8).write(to: url)
        staged = nil
        XCTAssertFalse(FileManager.default.fileExists(atPath: url.path))
    }
}

extension ChatTests {
    private enum WaitError: Error { case timedOut, pairingFailed }

    private func wait(_ store: DeviceStore, until match: (Snapshot) -> Bool) async throws -> Snapshot {
        let deadline = ContinuousClock.now.advanced(by: .seconds(15))
        repeat {
            let result = try await store.poll(peers: []).snapshot
            if result.step == "failed" { throw WaitError.pairingFailed }
            if match(result) { return result }
            try await Task.sleep(for: .milliseconds(50))
        } while ContinuousClock.now < deadline
        throw WaitError.timedOut
    }

    private func pair(_ old: DeviceStore, _ new: DeviceStore, history: String, restore: Bool = false) async throws {
        _ = try await old.run(.add(name: "Tablet", history: history), peers: [])
        let ready = try await wait(old) { $0.step == "waiting_join" }
        let endpoint = "127.0.0.1:\(ready.port)"
        _ = try await new.run(.pair(address: endpoint, name: "Phone", restore: restore), peers: [])
        let display = try await wait(new) { $0.step == "code" }
        let prompt = try await wait(old) { $0.step == "digits" }
        _ = try await old.run(.digits(token: prompt.token, value: display.code), peers: [])
        let match = try await wait(old) { $0.step == "matched" }
        let beforeReceipt = try await new.poll(peers: []).snapshot
        XCTAssertEqual(beforeReceipt.step, "code")
        do {
            _ = try await old.run(.acknowledge(prompt.token), peers: [])
            XCTFail("A stale pairing prompt was accepted")
        } catch {}
        _ = try await old.run(.acknowledge(match.token), peers: [])
        let confirmation = try await wait(new) { $0.step == "confirm" }
        _ = try await new.run(.confirm(token: confirmation.token, accept: true), peers: [])
        _ = try await wait(old) { $0.step == "added" && $0.online > 0 }
        _ = try await wait(new) { $0.step == "joined" && $0.online > 0 }
    }

    func testRecoveryRequiresTheApprovingDeviceToChooseAPreviousIdentity() async throws {
        let host = isolatedDevice()
        let previous = isolatedDevice()
        let fresh = isolatedDevice()
        let book = try await host.run(.open, peers: [])
        let primary = try XCTUnwrap(book.directory?.primary)
        let previousID = try await previous.run(.open, peers: []).snapshot.id
        let newID = try await fresh.run(.open, peers: []).snapshot.id
        try await pair(host, previous, history: "all")
        let ordinary = try await host.poll(peers: []).snapshot
        XCTAssertNil(ordinary.replacement)
        try await previous.close()
        _ = try await wait(host) { $0.online == 0 }
        try await pair(host, fresh, history: "new", restore: true)
        let status = try await host.poll(peers: []).snapshot
        XCTAssertEqual(status.replacement, newID)
        XCTAssertEqual(status.restore, true)
        let path = primary.path + "/restore"
        let data = try await host.exchange(.api(path))
        let requests = try JSONDecoder.mobile().decode(RestoreRequest.List.self, from: data).requests
        let request = try XCTUnwrap(requests.first)
        XCTAssertEqual(request.replacement, newID)
        XCTAssertEqual(request.state, "choose")
        XCTAssertNil(request.approval(owner: primary.device, previous: newID, rooms: []))
        XCTAssertNil(request.approval(owner: primary.device, previous: previousID, rooms: ["unknown"]))
        let approval = try XCTUnwrap(request.approval(owner: primary.device, previous: previousID, rooms: []))
        XCTAssertEqual(approval.chats, [])
        _ = try await host.exchange(.api(path, approval))
        let deadline = ContinuousClock.now + .seconds(10)
        repeat {
            let response = try await host.exchange(.api(path))
            let result = try JSONDecoder.mobile().decode(RestoreRequest.List.self, from: response)
            if result.requests.first?.state == "complete" {
                let current = try await host.poll(peers: []).directory
                XCTAssertEqual(current?.paired.map(\.id), [newID])
                return
            }
            try await Task.sleep(for: .milliseconds(100))
        } while ContinuousClock.now < deadline
        throw WaitError.timedOut
    }

    func testNearbyWaitsForDiscoveryAndRequiresConsent() async throws {
        let old = isolatedDevice()
        let new = isolatedDevice()
        _ = try await old.run(.open, peers: [])
        let guest = try await new.run(.open, peers: []).snapshot
        _ = try await old.run(.add(name: "Desk", history: "new"), peers: [])
        let ready = try await wait(old) { $0.step == "waiting_join" }
        let endpoint = "127.0.0.1:\(ready.port)"
        let start = try await new.run(.nearby(name: "Phone"), peers: ["invalid:0"])
        XCTAssertTrue(start.peerError)
        let search = start.snapshot
        XCTAssertTrue(search.pairing)
        XCTAssertEqual(search.step, "searching")
        let until = ContinuousClock.now.advanced(by: .seconds(15))
        var display = search
        while display.step == "searching", ContinuousClock.now < until {
            try await Task.sleep(for: .milliseconds(40))
            display = try await new.poll(peers: [endpoint]).snapshot
        }
        XCTAssertEqual(display.step, "code")
        XCTAssertFalse(display.grouped || display.pending)
        let prompt = try await wait(old) { $0.step == "digits" }
        _ = try await old.run(.digits(token: prompt.token, value: display.code), peers: [])
        let match = try await wait(old) { $0.step == "matched" }
        _ = try await old.run(.acknowledge(match.token), peers: [])
        let confirmation = try await wait(new) { $0.step == "confirm" }
        XCTAssertFalse(confirmation.grouped || confirmation.pending)
        _ = try await new.run(.confirm(token: confirmation.token, accept: true), peers: [])
        let joined = try await wait(new) { $0.step == "joined" && $0.online > 0 }
        XCTAssertEqual(joined.id, guest.id)
        _ = try await wait(old) { $0.step == "added" && $0.online > 0 }
    }

    func testCancelNearbyDoesNotLeaveAConnection() async throws {
        let guest = isolatedDevice()
        let start = try await guest.run(.open, peers: []).snapshot
        _ = try await guest.run(.nearby(name: "Guest"), peers: [])
        _ = try await guest.run(.cancel, peers: [])
        let until = ContinuousClock.now.advanced(by: .seconds(5))
        var result = try await guest.poll(peers: []).snapshot
        while result.pairing, ContinuousClock.now < until {
            try await Task.sleep(for: .milliseconds(30))
            result = try await guest.poll(peers: []).snapshot
        }
        XCTAssertEqual(result.error, "canceled")
        XCTAssertFalse(result.grouped || result.pending || result.pairing)
        let reopened = try await guest.run(.reopen(nil), peers: []).snapshot
        XCTAssertEqual(reopened.id, start.id)
        XCTAssertFalse(reopened.grouped || reopened.pending || reopened.pairing)
    }

    func testNearbyReplacesManualSelection() throws {
        var candidates = PeerCandidates()
        var last = ""
        try candidates.select("192.0.2.5:45678") { last = $0 }
        enum Invalid: Error { case target }
        let accepted = try candidates.discover(["invalid"]) {
            if $0 == "invalid" { throw Invalid.target }
            last = $0
        }
        XCTAssertFalse(accepted)
        XCTAssertTrue(last.isEmpty)
        try candidates.refresh(["192.0.2.6:45678"]) { last = $0 }
        XCTAssertEqual(last, "192.0.2.6:45678")
    }

    @MainActor
    func testCodeFieldUsesSixSlotsAndOneEditor() throws {
        let field = CodeField(frame: CGRect(x: 0, y: 0, width: 328, height: 60))
        var result = ""
        field.onEdit = { result = $0 }
        XCTAssertLessThan(field.caretRect(for: field.beginningOfDocument).midX, 50)
        let empty = NSRange(location: 0, length: 0)
        XCTAssertFalse(field.textField(field, shouldChangeCharactersIn: empty, replacementString: "12A456"))
        XCTAssertFalse(field.textField(field, shouldChangeCharactersIn: empty, replacementString: "1234567"))
        XCTAssertTrue(result.isEmpty)
        XCTAssertFalse(field.textField(field, shouldChangeCharactersIn: empty, replacementString: "098 765"))
        XCTAssertEqual(result, "098765")
        XCTAssertEqual(field.text, result)
        XCTAssertTrue(field.textField(field, shouldChangeCharactersIn: NSRange(location: 5, length: 1), replacementString: ""))
        XCTAssertFalse(field.textField(field, shouldChangeCharactersIn: empty, replacementString: "0"))
        let third = try XCTUnwrap(field.closestPosition(to: CGPoint(x: 120, y: 30)))
        XCTAssertEqual(field.offset(from: field.beginningOfDocument, to: third), 2)
        let last = try XCTUnwrap(field.closestPosition(to: CGPoint(x: 320, y: 30)))
        XCTAssertEqual(field.offset(from: field.beginningOfDocument, to: last), 6)
        XCTAssertGreaterThan(field.caretRect(for: last).minX, 310)
        field.text = "01x23 4567"
        field.sendActions(for: .editingChanged)
        XCTAssertEqual(result, "012345")
        XCTAssertEqual(field.text, result)
        let window = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { ($0 as? UIWindowScene)?.keyWindow }.first)
        window.addSubview(field)
        defer { field.removeFromSuperview() }
        XCTAssertTrue(field.isFirstResponder)
        field.text = "012"
        field.selectedTextRange = field.textRange(from: field.endOfDocument, to: field.endOfDocument)
        field.setNeedsLayout()
        field.layoutIfNeeded()
        let cells = try XCTUnwrap(field.subviews.compactMap { $0 as? UIStackView }.first)
        XCTAssertEqual(cells.arrangedSubviews.filter { $0.layer.borderWidth > 0 }.count, 1)
        field.redacted = true
        field.layoutIfNeeded()
        XCTAssertEqual(field.caretRect(for: field.endOfDocument), .zero)
        XCTAssertTrue(cells.arrangedSubviews.allSatisfy { $0.layer.borderWidth == 0 })
        XCTAssertEqual(cells.arrangedSubviews.compactMap { ($0 as? UILabel)?.text }.joined(), "")
    }

    func testPairingRequiresExplicitChoiceAndDisplayedMatch() async throws {
        let old = isolatedDevice()
        let new = isolatedDevice()
        let host = try await old.run(.open, peers: []).snapshot
        let guest = try await new.run(.open, peers: []).snapshot
        do {
            _ = try await old.run(.add(name: "Tablet", history: ""), peers: [])
            XCTFail("An empty history choice was accepted")
        } catch {}
        try await pair(old, new, history: "all")
        _ = try await old.exchange(.relay(true))
        let noCopy = try await old.exchange(.takeCopy)
        XCTAssertEqual(noCopy, Data([0]))
        _ = try await old.exchange(.relay(false))
        let text = UUID().uuidString
        let outgoing = try await old.run(.send(text), peers: [])
        let inbound = try await wait(new) { $0.messages.contains { $0.id == outgoing.sentID && $0.text == text && $0.author == host.id } }
        let reverse = try await new.run(.send(text), peers: [])
        _ = try await wait(old) { $0.messages.contains { $0.id == reverse.sentID && $0.text == text && $0.author == guest.id } }
        try await old.close()
        let checked = try await new.run(.reopen(try XCTUnwrap(inbound.messages.first)), peers: [])
        XCTAssertEqual(checked.check?.result, .matched)
    }

    @MainActor
    func testNativePageSymbolsExist() {
        for name in MainTab.allCases.map(\.icon) + Array(ChatIcon.symbols.values) {
            XCTAssertNotNil(UIImage(systemName: name), name)
        }
    }
}

extension ChatTests {
    func testBatchInvitationAndNewMessagesOnly() async throws {
        let owner = isolatedDevice()
        let first = isolatedDevice()
        let second = isolatedDevice()
        _ = try await owner.run(.open, peers: [])
        let firstID = try await first.run(.open, peers: []).snapshot.id
        let secondID = try await second.run(.open, peers: []).snapshot.id
        try await pair(owner, first, history: "all")
        let earlier = try await owner.run(.send("Before pairing"), peers: [])
        _ = try await wait(first) { $0.messages.contains { $0.id == earlier.sentID } }
        try await pair(owner, second, history: "new")
        let later = try await owner.run(.send("After pairing"), peers: [])
        let visible = try await wait(second) { $0.messages.contains { $0.id == later.sentID } }
        XCTAssertFalse(visible.messages.contains { $0.id == earlier.sentID })
        let room = try await request(Chat.self, owner, "/chats",
                                     ChatInput(name: "Two recipients", icon: "camera", devices: [firstID, secondID]))
        let sent = try await request(Receipt.self, owner, room.path + "/messages", ChatInput(text: "Private"))
        let id = try XCTUnwrap(sent.id)
        for guest in [first, second] {
            let deadline = ContinuousClock.now.advanced(by: .seconds(15))
            while true {
                let result = try await guest.poll(peers: [])
                XCTAssertFalse(result.snapshot.messages.contains { $0.id == id })
                if let received = result.directory?.chats.first(where: { $0.lastMessage?.id == id }) {
                    XCTAssertFalse(received.primary)
                    XCTAssertEqual(received.title, "Two recipients")
                    XCTAssertEqual(received.icon, "camera")
                    break
                }
                guard ContinuousClock.now < deadline else { throw WaitError.timedOut }
                try await Task.sleep(for: .milliseconds(60))
            }
        }
    }
}
