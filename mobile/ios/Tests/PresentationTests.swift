import XCTest
import UIKit
import SwiftUI
import Combine
@testable import KiteHopSample

final class PresentationTests: XCTestCase {
    private func peer(_ id: String, primary: String? = nil, removed: Bool = false) -> Peer {
        Peer(id: id, name: "Same display name", originalName: nil, primaryId: primary, online: false,
             current: !removed, removed: removed)
    }

    private func directory(revision: UInt64 = 1, removed: Bool = false, identity: String = "self") throws -> ChatDirectory {
        func chat(_ id: String, device: String, primary: Bool) -> Chat {
            Chat(id: id, name: id, primary: primary, device: device, grouped: true, pending: false,
                 revision: revision, incoming: nil, icon: nil, lastMessage: nil, authorName: nil,
                 members: nil, pendingDevices: nil)
        }
        let all = chat("all", device: identity, primary: true)
        let room = chat("room", device: "room-self", primary: false)
        let main = DeviceStatus(id: all.device, devices: [peer(identity), peer("a"), peer("b")], removed: false, preferences: nil)
        var result = try ChatDirectory(chats: [all, room], status: main)
        result.otherStatus[room.id] = DeviceStatus(id: room.device, devices: [
            peer(room.device, primary: identity, removed: removed), peer("room-a", primary: "a"),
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
        XCTAssertEqual(curtain.overrideUserInterfaceStyle, .unspecified)
        for style in [UIUserInterfaceStyle.dark, .light, .unspecified] {
            observer.appearance = style
            XCTAssertTrue(observer.cover === curtain)
            XCTAssertEqual(curtain.overrideUserInterfaceStyle, style)
        }
        XCTAssertTrue(scene.keyWindow === original)
        XCTAssertFalse(curtain.isUserInteractionEnabled)
        XCTAssertGreaterThan(curtain.windowLevel, .alert)
        let brand = try XCTUnwrap(curtain.rootViewController?.view)
        try assertCanvas(brand.backgroundColor)
        try assertCanvas(curtain.backgroundColor)
        XCTAssertEqual(brand.subviews.count, 2)
        let mark = try XCTUnwrap(brand.subviews.first as? UIImageView)
        let name = try XCTUnwrap(brand.subviews.last)
        let wordmark = try XCTUnwrap(name.subviews.first as? UIImageView)
        XCTAssertNotNil(mark.image)
        XCTAssertNotNil(wordmark.image)
        XCTAssertTrue(name.clipsToBounds)
        for size in [CGSize(width: 320, height: 540), CGSize(width: 1194, height: 834)] {
            brand.bounds = CGRect(origin: .zero, size: size)
            brand.layoutIfNeeded()
            for artwork in brand.subviews {
                XCTAssertTrue(brand.bounds.contains(artwork.frame))
                XCTAssertEqual(artwork.center.x, brand.bounds.midX, accuracy: 2)
            }
            XCTAssertLessThan(mark.frame.maxY, name.frame.minY)
            XCTAssertLessThan(wordmark.frame.minX, -wordmark.bounds.width * 0.2)
            XCTAssertEqual(wordmark.frame.maxX, name.bounds.width, accuracy: 1)
            XCTAssertEqual(wordmark.frame.maxY, name.bounds.height, accuracy: 1)
        }
        observer.hideContent()
        XCTAssertTrue(observer.cover === curtain)
        observer.showContent()
        XCTAssertTrue(curtain.isHidden)
        XCTAssertNil(observer.cover)
        observer.removeFromSuperview()
    }

    @MainActor
    func testControlsStayNeutralWhileSelectionAndSwitchesStayBlue() {
        for style in [UIUserInterfaceStyle.light, .dark] {
            let traits = UITraitCollection(userInterfaceStyle: style)
            for color in [Color.controlInk, .onControl, .outgoingBubble, .hop, .switchOn] {
                let resolved = UIColor(color).resolvedColor(with: traits)
                var red: CGFloat = 0, green: CGFloat = 0, blue: CGFloat = 0, alpha: CGFloat = 0
                XCTAssertTrue(resolved.getRed(&red, green: &green, blue: &blue, alpha: &alpha))
                if color == .switchOn || color == .hop {
                    XCTAssertGreaterThan(blue - green, 0.25)
                    XCTAssertGreaterThan(green - red, 0.1)
                } else {
                    XCTAssertEqual(red, green, accuracy: 0.01)
                    XCTAssertEqual(red, blue, accuracy: 0.01)
                }
            }
        }
    }

    @MainActor
    private func assertCanvas(_ color: UIColor?, file: StaticString = #filePath, line: UInt = #line) throws {
        let background = try XCTUnwrap(color, file: file, line: line)
        for style in [UIUserInterfaceStyle.light, .dark] {
            let canvas = background.resolvedColor(with: UITraitCollection(userInterfaceStyle: style))
            var red: CGFloat = 0, green: CGFloat = 0, blue: CGFloat = 0, alpha: CGFloat = 0
            XCTAssertTrue(canvas.getRed(&red, green: &green, blue: &blue, alpha: &alpha))
            let expected: CGFloat = style == .dark ? 25.0 / 255 : 248.0 / 255
            for channel in [red, green, blue] {
                XCTAssertEqual(channel, expected, accuracy: 0.002, file: file, line: line)
            }
            XCTAssertEqual(alpha, 1, file: file, line: line)
        }
    }

    @MainActor
    func testLaunchAndPrivacyUseAdaptiveKiteArtwork() throws {
        let launch = try XCTUnwrap(Bundle.main.object(forInfoDictionaryKey: "UILaunchScreen") as? [String: Any])
        XCTAssertEqual(launch["UIImageName"] as? String, "KiteMark")
        XCTAssertEqual(launch["UIColorName"] as? String, "KiteCanvas")
        try assertCanvas(UIColor(named: "KiteCanvas"))
        for style in [UIUserInterfaceStyle.light, .dark] {
            let traits = UITraitCollection(userInterfaceStyle: style)
            let kite = try XCTUnwrap(UIImage(named: "KiteMark", in: .main, compatibleWith: traits))
            let lockup = try XCTUnwrap(UIImage(named: "KiteWordmark", in: .main, compatibleWith: traits))
            XCTAssertNotEqual(kite.renderingMode, .alwaysTemplate)
            XCTAssertNotEqual(lockup.renderingMode, .alwaysTemplate)
            XCTAssertEqual(kite.size.width, 100, accuracy: 0.5)
            XCTAssertEqual(kite.size.height, 100, accuracy: 0.5)
            XCTAssertEqual(kite.size.width / kite.size.height, 1, accuracy: 0.02)
            XCTAssertEqual(lockup.size.width / lockup.size.height, 4.02, accuracy: 0.05)
        }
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

    func testKeyboardRestorationPreservesReadingPosition() {
        for pinned in [true, false] {
            let viewport = ConversationViewport()
            XCTAssertFalse(viewport.moveInput(to: 541))
            viewport.end = pinned ? 541.6 : 711
            viewport.pause()
            viewport.end = nil
            XCTAssertFalse(viewport.moveInput(to: 854))
            XCTAssertEqual(viewport.followsEnd, pinned)
            // The end marker can reappear after activation but before the keyboard.
            viewport.end = 711
            XCTAssertEqual(viewport.moveInput(to: 700), pinned)
            XCTAssertEqual(viewport.moveInput(to: 541), pinned)
            // The marker can also move before the composer does.
            viewport.end = 854
            XCTAssertFalse(viewport.moveInput(to: 854))
            XCTAssertEqual(viewport.moveInput(to: 541), pinned)
            viewport.readerScrolled()
            viewport.end = 640
            XCTAssertFalse(viewport.moveInput(to: 500))
            viewport.readerScrolled()
            viewport.end = 500.6
            XCTAssertTrue(viewport.moveInput(to: 480))
            viewport.readerScrolled()
            viewport.end = nil
            XCTAssertFalse(viewport.moveInput(to: 460))
            viewport.jumpToEnd()
            XCTAssertTrue(viewport.followsEnd)
        }
    }

    func testResumeRestoresOnlyClampedReadingPositions() {
        let viewport = ConversationViewport()
        XCTAssertFalse(viewport.moveInput(to: 541))
        viewport.jumpToEnd()
        viewport.end = 665
        XCTAssertNil(viewport.measure(offset: 906, limit: 1054))
        viewport.pause()
        // A non-drag scroll also changes the position captured on exit.
        XCTAssertFalse(viewport.followsEnd)
        XCTAssertNil(viewport.measure(offset: 741, limit: 741))
        XCTAssertFalse(viewport.moveInput(to: 854))
        viewport.end = 854
        viewport.pause()
        XCTAssertFalse(viewport.followsEnd)
        XCTAssertFalse(viewport.moveInput(to: 541))
        viewport.end = 665
        XCTAssertEqual(viewport.measure(offset: 741, limit: 1054), 906)
        XCTAssertNil(viewport.measure(offset: 906, limit: 1054))
        viewport.pause()
        XCTAssertNil(viewport.measure(offset: 741, limit: 741))
        viewport.readerScrolled()
        XCTAssertNil(viewport.measure(offset: 741, limit: 1054))
        viewport.end = 541
        viewport.pause()
        XCTAssertTrue(viewport.followsEnd)
        XCTAssertNil(viewport.measure(offset: 441, limit: 441))
        XCTAssertNil(viewport.measure(offset: 441, limit: 1054))
    }

    func testInvalidDirectoryIsAStorageFailure() throws {
        let book = try directory()
        XCTAssertThrowsError(try ChatDirectory(chats: [], status: book.status)) { error in
            guard case DeviceStore.Failure.storage = error else { return XCTFail("Expected storage failure") }
        }
    }

    @MainActor
    private func waitForOperation(_ model: SampleModel) async {
        let finished = expectation(description: "Operation completed")
        let observer = model.$busy.first(where: { !$0 }).sink { _ in finished.fulfill() }
        defer { observer.cancel() }
        await fulfillment(of: [finished], timeout: 5)
    }

    @MainActor
    func testInactiveRecoveryInvalidatesReadsWithoutAcceptingWrites() async throws {
        let book = try directory()
        let model = SampleModel(store: ResumeStore([book]))
        model.observe(.active)
        defer { model.observe(.inactive) }
        model.perform(.open)
        await waitForOperation(model)
        let first = model.readSession
        let write = model.revision
        model.observe(.inactive)
        XCTAssertFalse(model.foreground)
        XCTAssertNotNil(model.directory)
        model.submit(.api("/chats"), returning: Receipt.self) { _ in XCTFail("Inactive write") }
        XCTAssertFalse(model.busy)
        XCTAssertEqual(model.revision, write)
        model.observe(.active)
        XCTAssertTrue(model.foreground)
        XCTAssertNotEqual(model.readSession, first)
        XCTAssertEqual(model.directory, book)
    }

    @MainActor
    func testRapidResumeKeepsThePageButRequiresALiveSession() async throws {
        let book = try directory()
        let revoked = try directory(removed: true)
        let store = ResumeStore([book, book, revoked])
        let model = SampleModel(store: store)
        model.observe(.active)
        defer { model.observe(.inactive) }
        model.perform(.open)
        await waitForOperation(model)
        let first = HistoryRequest(directory: book, scope: "room", pages: 2, session: model.historySession)
        model.drafts["room"] = "unfinished"
        for _ in 0..<2 {
            model.observe(.inactive)
            model.observe(.background)
            XCTAssertNil(model.status)
            XCTAssertNil(model.directory)
            XCTAssertEqual(model.displayedDirectory, book)
            model.observe(.active)
            XCTAssertTrue(model.busy)
            XCTAssertFalse(model.showsActivity)
            XCTAssertEqual(model.displayedDirectory, book)
            model.submit(.api("/chats"), returning: Receipt.self) { _ in XCTFail("Sent before reopening") }
        }
        await waitForOperation(model)
        let events = await store.events
        XCTAssertEqual(events, ["open", "close", "close", "open"])
        XCTAssertEqual(model.directory, book)
        XCTAssertEqual(model.drafts["room"], "unfinished")
        let resumed = HistoryRequest(directory: book, scope: "room", pages: 2, session: model.historySession)
        XCTAssertNotEqual(first, resumed)
        let loader = HistoryLoader()
        loader.begin(first)
        loader.apply(HistoryBatch(more: true))
        loader.begin(resumed)
        XCTAssertFalse(loader.loading)
        model.observe(.background)
        model.observe(.active)
        await waitForOperation(model)
        XCTAssertEqual(model.displayedDirectory, revoked)
        XCTAssertNil(model.directory?.membership(try XCTUnwrap(book.chat("room"))))
        XCTAssertNil(model.drafts["room"])
    }

    @MainActor
    func testSuspendedDirectoryCannotServeReadsOrCarryDraftsIntoAnotherIdentity() async throws {
        let book = try directory()
        let other = try directory(identity: "other")
        let store = ResumeStore([book, other])
        let model = SampleModel(store: store)
        model.observe(.active)
        defer { model.observe(.inactive) }
        model.perform(.open)
        await waitForOperation(model)
        model.drafts["all"] = "private"
        model.draft = "test"
        model.observe(.background)
        model.observe(.active)
        do {
            _ = try await model.data(.api("/chats"))
            XCTFail("A suspended directory served live data")
        } catch is CancellationError {}
        await waitForOperation(model)
        XCTAssertEqual(model.directory, other)
        XCTAssertTrue(model.drafts.isEmpty)
        XCTAssertTrue(model.draft.isEmpty)
        let events = await store.events
        XCTAssertFalse(events.contains("exchange"))
    }

    @MainActor
    func testManualReopenDistinguishesRefusedCheckFromLostSession() async throws {
        let book = try directory()
        let store = ResumeStore([book, nil])
        let model = SampleModel(store: store)
        model.observe(.active)
        defer { model.observe(.inactive) }
        model.perform(.open)
        await waitForOperation(model)
        model.perform(.reopen(SampleMessage(id: "gone", author: "other", text: "")))
        await waitForOperation(model)
        XCTAssertNotNil(model.actionError)
        XCTAssertEqual(model.directory, book)
        model.perform(.reopen(nil))
        await waitForOperation(model)
        XCTAssertNotNil(model.problem)
        XCTAssertNil(model.displayedDirectory)
        XCTAssertNil(model.status)
        let events = await store.events
        XCTAssertEqual(events.last, "close")
    }

    @MainActor
    func testFailedResumeDropsThePageUntilExplicitRetry() async throws {
        let book = try directory()
        let store = ResumeStore([book, nil, book])
        let model = SampleModel(store: store)
        model.observe(.active)
        defer { model.observe(.inactive) }
        model.perform(.open)
        await waitForOperation(model)
        model.observe(.background)
        model.observe(.active)
        await waitForOperation(model)
        XCTAssertNotNil(model.problem)
        XCTAssertNil(model.displayedDirectory)
        XCTAssertNil(model.status)
        model.observe(.background)
        model.observe(.active)
        XCTAssertFalse(model.busy)
        model.perform(.open)
        await waitForOperation(model)
        XCTAssertNil(model.problem)
        XCTAssertEqual(model.directory, book)
    }
}

private actor ResumeStore: SampleStore {
    private var openings: [ChatDirectory?]
    private var current: DeviceStore.Update?
    private(set) var events: [String] = []

    init(_ openings: [ChatDirectory?]) { self.openings = openings }

    func run(_ action: DeviceStore.Action, peers: [String]) throws -> DeviceStore.Update {
        events.append("open")
        if case .reopen(.some) = action { throw DeviceStore.Failure.staleMessage }
        guard !openings.isEmpty else { throw DeviceStore.Failure.storage }
        guard let book = openings.removeFirst() else {
            // A snapshot without its matching directory cannot replace a suspended page.
            if case .open = action {
                let snapshot = Snapshot(id: "self", port: 0, grouped: true, online: 0, pending: false,
                                        step: "idle", code: "", token: "", error: "", messages: [])
                return DeviceStore.Update(snapshot: snapshot)
            }
            throw DeviceStore.Failure.storage
        }
        let snapshot = Snapshot(id: book.status.id, port: 0, grouped: true, online: 0, pending: false,
                                step: "idle", code: "", token: "", error: "", messages: [])
        let update = DeviceStore.Update(snapshot: snapshot, directory: book)
        current = update
        return update
    }

    func poll(peers: [String]) throws -> DeviceStore.Update {
        guard let current else { throw DeviceStore.Failure.storage }
        return current
    }

    func exchange(_ request: DeviceRequest) throws -> Data {
        events.append("exchange")
        throw DeviceStore.Failure.storage
    }

    func close() {
        current = nil
        events.append("close")
    }
}
