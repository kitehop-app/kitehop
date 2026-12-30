import XCTest
import SwiftUI
@testable import KiteHopSample

final class ReaderTests: XCTestCase {
    func testTallImageFitsWidthAndClampsTapsAtEitherEdge() throws {
        let size = CGSize(width: 900, height: 9000)
        let layout = try XCTUnwrap(PhotoLayout(image: size, window: CGSize(width: 390, height: 800)))
        XCTAssertEqual(layout.fit, 800 / 9000.0, accuracy: 0.0001)
        XCTAssertEqual(layout.detail * size.width, 390, accuracy: 0.01)
        XCTAssertEqual(layout.offset(center: .zero, scale: layout.fit).x, -155, accuracy: 0.01)
        XCTAssertEqual(layout.offset(center: .zero, scale: layout.detail).y, 0)
        let nearBottom = layout.offset(center: CGPoint(x: 20, y: 8960), scale: layout.detail)
        XCTAssertEqual(nearBottom.x, 0, accuracy: 0.01)
        XCTAssertEqual(nearBottom.y, 3100, accuracy: 0.01)
        let read = layout.offset(center: CGPoint(x: 480, y: 3200), scale: layout.detail)
        XCTAssertEqual((read.y + 400) / layout.detail, 3200, accuracy: 0.01)
        XCTAssertNil(PhotoLayout(image: .zero, window: size))
        XCTAssertNil(PhotoLayout(image: size, window: CGSize(width: 0, height: 300)))
        XCTAssertNil(PhotoLayout(image: size, window: CGSize(width: CGFloat.infinity, height: 300)))
    }

    func testResizePreservesFitOrDetailWithinNewLimits() throws {
        let photo = CGSize(width: 1800, height: 1125)
        let narrow = try XCTUnwrap(PhotoLayout(image: photo, window: CGSize(width: 360, height: 600)))
        let wide = try XCTUnwrap(PhotoLayout(image: photo, window: CGSize(width: 960, height: 720)))
        XCTAssertEqual(wide.resizedScale(from: narrow, scale: narrow.fit), wide.fit)
        XCTAssertEqual(wide.resizedScale(from: narrow, scale: narrow.fit * 3), wide.fit * 3, accuracy: 0.01)
        XCTAssertEqual(wide.resizedScale(from: narrow, scale: narrow.maximum), wide.maximum, accuracy: 0.01)
        let small = try XCTUnwrap(PhotoLayout(image: CGSize(width: 12, height: 8), window: wide.window))
        XCTAssertEqual(small.fit, 1)
        XCTAssertEqual(small.offset(center: .zero, scale: 1), CGPoint(x: -474, y: -356))
    }

    @MainActor
    func testNativeViewportKeepsReadingPositionAcrossRotationAndSplitView() throws {
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        let image = UIGraphicsImageRenderer(size: CGSize(width: 300, height: 2400), format: format).image { renderer in
            UIColor.white.setFill()
            renderer.fill(CGRect(x: 0, y: 0, width: 300, height: 2400))
        }
        let view = ImageViewport(image: image)
        view.frame = CGRect(x: 0, y: 0, width: 150, height: 300)
        view.layoutIfNeeded()
        XCTAssertEqual(view.minimumZoomScale, 0.125, accuracy: 0.001)
        view.zoomIn(at: CGPoint(x: 150, y: 1700), animated: false)
        view.layoutIfNeeded()
        XCTAssertEqual(view.zoomScale, 0.5, accuracy: 0.005)
        XCTAssertEqual(view.bounds.midY / view.zoomScale, 1700, accuracy: 3)
        view.contentOffset.y = 500
        let center = view.bounds.midY / view.zoomScale
        for size in [CGSize(width: 300, height: 160), CGSize(width: 210, height: 330)] {
            view.frame = CGRect(origin: .zero, size: size)
            view.layoutIfNeeded()
            XCTAssertEqual(view.zoomScale * image.size.width, size.width, accuracy: 1)
            XCTAssertEqual(view.bounds.midY / view.zoomScale, center, accuracy: 3)
        }
        let actions = try XCTUnwrap(view.photo.accessibilityCustomActions)
        XCTAssertEqual(actions.count, 2)
        XCTAssertTrue(view.photo.isAccessibilityElement)
        let escape = try XCTUnwrap(view.keyCommands?.first { $0.input == UIKeyCommand.inputEscape })
        var closed = false
        view.close = { closed = true }
        XCTAssertTrue(view.canBecomeFirstResponder)
        XCTAssertTrue(view.responds(to: escape.action))
        _ = view.perform(escape.action)
        XCTAssertTrue(closed)
    }

    func testPageNumbersAndLocalDocumentAllowList() {
        XCTAssertEqual(PageJump(" 07 ", count: 7)?.page, 7)
        for value in ["", "-1", "0", "8", "1.5", "2/7", "  ", String(repeating: "9", count: 50)] {
            XCTAssertNil(PageJump(value, count: 7))
        }
        XCTAssertNil(PageJump("1", count: 0))
        XCTAssertNotEqual(PageJump("4", count: 9), PageJump("4", count: 9))
        for name in ["report.DOCX", "data.xlsx", "slides.pptx", "clip.mov", "audio.m4a"] {
            XCTAssertEqual(PreviewKind(name), .system)
            XCTAssertTrue(PreviewKind.allowsQuickLook(name))
        }
        for name in ["site.html", "link.url", "draw.svg", "feed.m3u8", "track.webloc", "file.docm", "unknown"] {
            XCTAssertFalse(PreviewKind.allowsQuickLook(name))
        }
    }

    func testOldReaderCannotReopenAgainstInactiveStaleOrRemovedDirectory() throws {
        func book(_ device: String, removed: Bool = false) throws -> ChatDirectory {
            let chat = Chat(id: "all", name: "all", primary: true, device: device, grouped: true, pending: false,
                            revision: 1, incoming: nil, icon: nil, lastMessage: nil, authorName: nil,
                            members: nil, pendingDevices: nil)
            let peer = Peer(id: device, name: "Local", originalName: nil, online: false, current: true, removed: removed)
            return try ChatDirectory(chats: [chat], status: DeviceStatus(id: device, devices: [peer],
                                                                         removed: removed, preferences: nil))
        }
        let live = try book("first")
        let message = Message(id: "example", timeMs: 0, author: "first", text: nil, file: "document.pdf")
        let item = HistoryItem(chat: live.primary, message: message, author: "Local", file: nil)
        func scope(_ directory: ChatDirectory?, phase: ScenePhase = .active, active: Bool = true, session: Int = 1) -> ReaderAccess? {
            ReaderAccess(item: item, directory: directory, foreground: active, phase: phase, session: session)
        }
        XCTAssertNil(scope(nil))
        XCTAssertNil(scope(live, phase: .inactive))
        XCTAssertNil(scope(live, phase: .background))
        XCTAssertNil(scope(live, active: false))
        XCTAssertNil(scope(try book("first", removed: true)))
        XCTAssertNil(scope(try book("replacement")))
        XCTAssertNotNil(scope(live))
        XCTAssertNotEqual(scope(live), scope(live, session: 2))
    }

    @MainActor
    func testReleasingPreviewRemovesOnlyItsTemporaryCopy() async throws {
        let session = AttachmentSession()
        let operation = session.open({
            let file = try Attachment(name: "private.txt")
            try Data("local sample".utf8).write(to: file.url)
            return file
        }) { XCTFail("Could not prepare sample") }
        await operation.value
        let url = try XCTUnwrap(session.preview)
        XCTAssertTrue(FileManager.default.fileExists(atPath: url.path))
        var share = session.exported
        session.clear()
        XCTAssertNil(session.exported)
        XCTAssertEqual(try String(contentsOf: XCTUnwrap(share?.url), encoding: .utf8), "local sample")
        share = nil
        XCTAssertFalse(FileManager.default.fileExists(atPath: url.path))
    }
}

extension ReaderTests {
    func testShareOnlySurvivesAnInactivePromptForTheSameStoreAndMembers() throws {
        let room = Chat(id: "chat", name: "Room", primary: true, device: "self", grouped: true, pending: false,
                        revision: 1, incoming: nil, icon: nil, lastMessage: nil, authorName: nil,
                        members: nil, pendingDevices: nil)
        let message = Message(id: "one", timeMs: 0, author: "self", text: nil, file: "report.txt")
        let item = HistoryItem(chat: room, message: message, author: "Local", file: nil)
        let peer = Peer(id: "self", name: "Here", originalName: nil, online: false, current: true, removed: false)
        let status = DeviceStatus(id: "self", devices: [peer], removed: false, preferences: nil)
        let live = try ChatDirectory(chats: [room], status: status)
        func state(_ directory: ChatDirectory?, _ phase: ScenePhase, _ active: Bool, _ read: Int, _ history: Int = 1) -> ReaderShareScope {
            ReaderShareScope(access: ReaderAccess(item: item, directory: directory, session: read),
                             phase: phase, foreground: active, historySession: history)
        }
        let start = state(live, .active, true, 3)
        let prompt = state(live, .inactive, true, 3)
        let paused = state(live, .inactive, false, 4)
        let resume = state(live, .active, true, 4)
        XCTAssertTrue(prompt.permitsContinuation(from: start))
        XCTAssertTrue(paused.permitsContinuation(from: prompt))
        XCTAssertTrue(resume.permitsContinuation(from: paused))
        XCTAssertTrue(state(live, .inactive, false, 5).permitsContinuation(from: resume))
        XCTAssertFalse(state(live, .inactive, false, 5).permitsContinuation(from: paused))
        XCTAssertFalse(state(live, .active, false, 3).permitsContinuation(from: start))
        XCTAssertFalse(state(live, .background, false, 4).permitsContinuation(from: prompt))
        XCTAssertFalse(resume.permitsContinuation(from: start))
        XCTAssertFalse(state(live, .active, true, 4, 2).permitsContinuation(from: paused))
        XCTAssertFalse(state(nil, .inactive, false, 4).permitsContinuation(from: start))
        var other = live
        other.status.devices.append(Peer(id: "new", name: "Other", originalName: nil, online: false, current: true, removed: false))
        XCTAssertFalse(state(other, .active, true, 3).permitsContinuation(from: start))
        other.status = DeviceStatus(id: "self", devices: [peer], removed: true, preferences: nil)
        XCTAssertFalse(state(other, .active, true, 3).permitsContinuation(from: start))
        var ended = room
        ended.dissolved = true
        let dissolved = try ChatDirectory(chats: [ended], status: status)
        XCTAssertFalse(state(dissolved, .active, true, 3).permitsContinuation(from: start))
    }

    func testLongPhotoKeepsDetailWithinAPixelBudget() {
        XCTAssertEqual(Attachment.previewLimit(width: 1100, height: 12_000), 12_000)
        XCTAssertEqual(Attachment.previewLimit(width: 360, height: 40_000), 16_384)
        XCTAssertEqual(Attachment.previewLimit(width: 6000, height: 6000), 4000)
        for (w, h) in [(1800, 18_000), (98_000, 5), (5120, 2900), (4001, 4001)] {
            let edge = Attachment.previewLimit(width: w, height: h)
            let other = Int(ceil(Double(edge) * Double(min(w, h)) / Double(max(w, h))))
            XCTAssertLessThanOrEqual(edge * other, 16_000_000)
            XCTAssertLessThanOrEqual(edge, 16_384)
        }
    }

    @MainActor
    func testDocumentInsetsKeepTheWholeWindowScrollableAndReactToSourceMode() {
        let view = ReaderTextView()
        var key = SelectableTextView.Content(text: "Sample", outgoing: false, markdown: false,
                                             scheme: .light, dynamicSize: .large, bold: false, document: true)
        view.displayed = key
        view.frame = CGRect(x: 0, y: 0, width: 1100, height: 650)
        view.layoutIfNeeded()
        XCTAssertEqual(view.textContainerInset.left, 181)
        XCTAssertEqual(view.bounds.width, 1100)
        key.monospaced = true
        XCTAssertNotEqual(view.displayed, key)
        view.displayed = key
        view.setNeedsLayout()
        view.layoutIfNeeded()
        XCTAssertEqual(view.textContainerInset.left, 21)
        key.monospaced = false
        view.displayed = key
        view.frame.size.width = 390
        view.layoutIfNeeded()
        XCTAssertEqual(view.textContainerInset.right, 21)
    }
}
