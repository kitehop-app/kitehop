import XCTest
import UIKit
@testable import KiteHopSample

final class PresentationTests: XCTestCase {
    private func peer(_ id: String, primary: String? = nil, removed: Bool = false) -> Peer {
        Peer(id: id, name: "Same display name", originalName: nil, primaryId: primary, online: false,
             current: !removed, removed: removed)
    }

    private func directory(revision: UInt64 = 1, removed: Bool = false) throws -> ChatDirectory {
        func chat(_ id: String, device: String, primary: Bool) -> Chat {
            Chat(id: id, name: id, primary: primary, device: device, grouped: true, pending: false,
                 revision: revision, incoming: nil, icon: nil, lastMessage: nil, authorName: nil,
                 members: nil, pendingDevices: nil)
        }
        let all = chat("all", device: "self", primary: true)
        let room = chat("room", device: "room-self", primary: false)
        let main = DeviceStatus(id: all.device, devices: [peer("self"), peer("a"), peer("b")], removed: false, preferences: nil)
        var result = try ChatDirectory(chats: [all, room], status: main)
        result.otherStatus[room.id] = DeviceStatus(id: room.device, devices: [
            peer(room.device, primary: "self", removed: removed), peer("room-a", primary: "a"),
            peer("unknown"), peer("former", removed: true)
        ], removed: removed, preferences: nil)
        return result
    }

    func testInvitationSelectionDropsExpiredTargetsAndCancelsApproval() throws {
        let book = try directory()
        let room = try XCTUnwrap(book.chat("room"))
        let valid = book.eligible(for: room)
        XCTAssertEqual(valid.map(\.id), ["b"])
        var selection = InvitationSelection(target: "a", eligible: valid)
        XCTAssertTrue(selection.ids.isEmpty)
        selection.ids.insert("b")
        selection.ask()
        XCTAssertTrue(selection.matchesRequest)
        selection.refresh(["b"])
        XCTAssertTrue(selection.confirmation)
        selection.refresh([])
        XCTAssertTrue(selection.ids.isEmpty)
        XCTAssertFalse(selection.confirmation)
        XCTAssertFalse(selection.matchesRequest)
    }

    func testOnlyVerifiedMappingsLinkRoomMembersToPairedDevices() throws {
        let book = try directory()
        let room = try XCTUnwrap(book.chat("room"))
        XCTAssertEqual(book.members(room).map(\.id), ["self", "a", "unknown"])
        let revoked = try directory(removed: true)
        XCTAssertTrue(revoked.members(room).isEmpty)
        XCTAssertFalse(revoked.canManage(room))
        XCTAssertTrue(revoked.eligible(for: room).isEmpty)
        XCTAssertTrue(HistoryRequest(directory: revoked, scope: room.id, pages: 1).chats.isEmpty)
        XCTAssertEqual(HistoryRequest(directory: revoked, scope: nil, pages: 1).chats.map(\.id), ["all"])
    }

    @MainActor
    func testRevisionRefreshPreservesReadingAndInputUntilAccessIsLost() throws {
        let loader = HistoryLoader()
        let book = try directory()
        let room = try XCTUnwrap(book.chat("room"))
        let request = HistoryRequest(directory: book, scope: room.id, pages: 1)
        loader.begin(request)
        let message = Message(id: "first", timeMs: 0, author: "room-a", text: nil, file: "sample.txt")
        let item = HistoryItem(chat: room, message: message, author: "Tablet", file: nil)
        loader.apply(HistoryBatch(items: [item], more: true))
        loader.selected = item
        let update = HistoryRequest(directory: try directory(revision: 2), scope: room.id, pages: 1)
        XCTAssertNotEqual(update, request)
        loader.begin(update)
        XCTAssertFalse(loader.loading)
        loader.apply(HistoryBatch(items: [], more: true))
        XCTAssertEqual(loader.selected, item)
        loader.begin(HistoryRequest(directory: try directory(removed: true), scope: room.id, pages: 1))
        XCTAssertNil(loader.selected)
    }

    @MainActor
    func testMatchNeedsTwoVisibleFramesAndCanRetryUntilAcknowledged() {
        let parent = UIView(frame: CGRect(x: 0, y: 0, width: 200, height: 200))
        let label = UIView(frame: CGRect(x: 10, y: 10, width: 100, height: 50))
        parent.addSubview(label)
        parent.alpha = 0
        XCTAssertFalse(DisplayGate.visible(label))
        parent.alpha = 1
        parent.clipsToBounds = true
        label.frame.origin.y = 240
        XCTAssertFalse(DisplayGate.visible(label))
        label.frame.origin.y = 10
        XCTAssertTrue(DisplayGate.visible(label))
        var gate = DisplayGate()
        XCTAssertFalse(gate.ready(visible: true, at: 0))
        XCTAssertFalse(gate.ready(visible: false, at: 1))
        XCTAssertFalse(gate.ready(visible: true, at: 2))
        XCTAssertTrue(gate.ready(visible: true, at: 2.02))
        XCTAssertFalse(gate.ready(visible: true, at: 2.04))
        XCTAssertTrue(gate.ready(visible: true, at: 2.5))
    }

    @MainActor
    func testMatchUsesTheIntersectionOfNestedClipRegions() {
        let outer = UIView(frame: CGRect(x: 0, y: 0, width: 100, height: 100))
        let inner = UIView(frame: CGRect(x: 0, y: 120, width: 100, height: 100))
        let label = UIView(frame: CGRect(x: 0, y: -100, width: 100, height: 150))
        outer.clipsToBounds = true
        inner.clipsToBounds = true
        outer.addSubview(inner)
        inner.addSubview(label)
        XCTAssertFalse(DisplayGate.visible(label))
        inner.frame.origin.y = 85
        XCTAssertTrue(DisplayGate.visible(label))
    }

    func testPrimaryAdditionHonorsEarlyRemovalAndIncomingMembership() throws {
        let book = try directory()
        XCTAssertTrue(book.canAdd(to: book.primary, removed: false))
        XCTAssertFalse(book.canAdd(to: book.primary, removed: true))
        for incoming in [true, false] {
            let chat = Chat(id: "all", name: "", primary: true, device: "self", grouped: false, pending: false,
                            revision: nil, incoming: incoming, icon: nil, lastMessage: nil, authorName: nil,
                            members: nil, pendingDevices: nil)
            let ungrouped = try ChatDirectory(chats: [chat], status: book.status)
            XCTAssertEqual(ungrouped.rooms(for: "self").isEmpty, incoming)
            XCTAssertEqual(ungrouped.canAdd(to: chat, removed: true), !incoming)
        }
    }

    @MainActor
    func testCoverProtectsPresentedWindowsWithoutBecomingKey() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let host = UIWindow(windowScene: scene)
        let observer = ScenePrivacyCover.Observer()
        host.addSubview(observer)
        observer.hideContent()
        XCTAssertNil(observer.cover)
        let original = scene.keyWindow
        observer.mode = .scene
        let curtain = try XCTUnwrap(observer.cover)
        XCTAssertFalse(curtain.isHidden)
        XCTAssertFalse(curtain.isKeyWindow)
        XCTAssertFalse(curtain.canBecomeKey)
        XCTAssertTrue(scene.keyWindow === original)
        XCTAssertFalse(curtain.isUserInteractionEnabled)
        XCTAssertGreaterThan(curtain.windowLevel, .alert)
        let brand = try XCTUnwrap(curtain.rootViewController?.view)
        XCTAssertEqual(brand.backgroundColor, UIColor(red: 1, green: 190 / 255, blue: 77 / 255, alpha: 1))
        let images = brand.subviews.compactMap { $0 as? UIImageView }
        XCTAssertEqual(images.count, 2)
        let rabbit = try XCTUnwrap(images.first)
        let name = try XCTUnwrap(images.last)
        for size in [CGSize(width: 320, height: 540), CGSize(width: 1194, height: 834)] {
            brand.bounds = CGRect(origin: .zero, size: size)
            brand.layoutIfNeeded()
            for image in images {
                XCTAssertNotNil(image.image)
                XCTAssertTrue(brand.bounds.contains(image.frame))
                XCTAssertEqual(image.center.x, brand.bounds.midX, accuracy: 2)
            }
            XCTAssertLessThan(rabbit.frame.maxY, name.frame.minY)
        }
        observer.hideContent()
        XCTAssertTrue(observer.cover === curtain)
        observer.showContent()
        XCTAssertTrue(curtain.isHidden)
        XCTAssertNil(observer.cover)
        observer.removeFromSuperview()
    }

    @MainActor
    func testPairingMaskIsIndependentOfScenePreference() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let host = UIWindow(windowScene: scene)
        let screen = ScenePrivacyCover.Observer()
        let code = ScenePrivacyCover.Observer()
        code.mode = .digits
        host.addSubview(screen)
        host.addSubview(code)
        defer { screen.removeFromSuperview(); code.removeFromSuperview() }
        screen.hideContent()
        code.hideContent()
        XCTAssertNil(screen.cover)
        XCTAssertNil(code.cover)
        XCTAssertEqual(code.backgroundColor?.cgColor.alpha, 1)
        screen.mode = .scene
        XCTAssertNotNil(screen.cover)
        screen.mode = .off
        XCTAssertNil(screen.cover)
        XCTAssertEqual(code.backgroundColor?.cgColor.alpha, 1)
        code.showContent()
        XCTAssertEqual(code.backgroundColor?.cgColor.alpha, 0)
        screen.mode = .scene
        XCTAssertNotNil(screen.cover)
        screen.detach()
        XCTAssertNil(screen.cover)
    }

    func testUnknownNotificationPreferenceIsPrivate() {
        for raw in ["", "future", "private"] {
            XCTAssertEqual(DeviceStatus.Preferences(preview: raw).presentation, "private")
        }
        for raw in ["source", "full"] {
            XCTAssertEqual(DeviceStatus.Preferences(preview: raw).presentation, raw)
        }
    }
}

extension PresentationTests {
    func testInviteAndDevicePagesUseTheSameVerifiedMemberships() throws {
        let book = try directory()
        XCTAssertEqual(book.invitationChoices(for: "a").count, 0)
        XCTAssertEqual(book.invitationChoices(for: "b").map(\.id), ["room"])
        XCTAssertEqual(book.rooms(for: "a").map(\.id), ["all", "room"])
        XCTAssertEqual(book.rooms(for: "b").map(\.id), ["all"])
        var revoked = try directory(removed: true)
        XCTAssertFalse(revoked.roomNames("a").contains("room"))
        revoked.status = DeviceStatus(id: "self", devices: [peer("self", removed: true)], removed: true, preferences: nil)
        XCTAssertFalse(revoked.canAddDevices)
        XCTAssertTrue(revoked.invitationChoices(for: nil).isEmpty)
        XCTAssertTrue(revoked.eligible(for: nil).isEmpty)
    }

    func testCancelledSecondaryReadNeverReplacesAMembershipSnapshot() throws {
        let original = try directory()
        var updated = original
        XCTAssertThrowsError(try updated.loadMemberships(previous: nil) { _ in throw CancellationError() }) {
            XCTAssertTrue($0 is CancellationError)
        }
        XCTAssertEqual(updated, original)
        try updated.loadMemberships(previous: original) { _ in
            XCTFail("Unchanged room should have been reused")
            throw DeviceStore.Failure.operation
        }
        XCTAssertEqual(updated, original)
    }

    @MainActor
    func testReaderIgnoresLateExportAndLateFailureAfterDismissal() async throws {
        for failure in [false, true] {
            let session = AttachmentSession()
            let started = expectation(description: "Export suspended")
            var release: CheckedContinuation<Void, Never>?
            let job = session.open({
                await withCheckedContinuation { release = $0; started.fulfill() }
                if failure { throw DeviceStore.Failure.storage }
                return try Attachment(name: "file.txt")
            }) { XCTFail("A closed reader displayed an error") }
            await fulfillment(of: [started], timeout: 3)
            session.clear()
            release?.resume()
            await job.value
            XCTAssertNil(session.exported)
            XCTAssertNil(session.preview)
            XCTAssertFalse(session.exporting)
        }
    }

    @MainActor
    func testTransientReadRetriesButRetiredTaskDoesNotPublish() async throws {
        var calls = 0
        let result = try await attachmentRead {
            calls += 1
            if calls == 1 { throw CancellationError() }
            return "ready"
        }
        XCTAssertEqual(result, "ready")
        XCTAssertEqual(calls, 2)
        let cancelled = Task {
            try await attachmentRead {
                withUnsafeCurrentTask { $0?.cancel() }
                return "stale"
            }
        }
        do {
            _ = try await cancelled.value
            XCTFail("Published a cancelled file read")
        } catch is CancellationError {}
    }

    @MainActor
    func testRepeatedPagingLeavesInputEnabledAndOnlyRequestsOnePage() {
        let loader = HistoryLoader()
        loader.apply(HistoryBatch(more: true))
        loader.nextPage()
        loader.nextPage()
        XCTAssertEqual(loader.pages, 2)
        XCTAssertTrue(loader.paging)
        XCTAssertFalse(loader.loading)
        loader.apply(HistoryBatch(more: false))
        XCTAssertFalse(loader.paging)
    }
}
