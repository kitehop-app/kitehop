import XCTest
@testable import KiteHopSample

@MainActor
private final class TestBoard: RelayBoard {
    var active = true
    var version = 7
    var contents = ClipboardValue(kind: "text", bytes: Data("prior".utf8))
    var beforeRead: (() -> Void)?
    var beforePaste: (() -> Void)?
    var textAvailable = true
    var hasText: Bool {
        beforeTextCheck?()
        return textAvailable
    }
    var beforeTextCheck: (() -> Void)?
    var allowPaste = true
    var pasteAttempts = 0
    var reads = 0
    var writes = 0

    func tryPastingText() -> Bool {
        pasteAttempts += 1
        beforePaste?()
        return allowPaste
    }

    func read() async -> ClipboardValue {
        reads += 1
        beforeRead?()
        return contents
    }

    func write(_ value: ClipboardValue) {
        contents = value
        writes += 1
        version += 1
    }
}

private actor TestTransport: SampleStore {
    private(set) var sent: [ClipboardValue] = []
    private var packet = Data()
    private(set) var leases: [Bool] = []
    private var restarted: XCTestExpectation?
    func signalRestart(_ expectation: XCTestExpectation) { restarted = expectation }
    private var held: CheckedContinuation<Void, Never>?
    private var started: XCTestExpectation?

    func queue(_ data: Data, pause: XCTestExpectation? = nil) {
        packet = data
        started = pause
    }

    func resume() { held?.resume(); held = nil }

    func exchange(_ request: DeviceRequest) async throws -> Data {
        switch request {
        case let .copy(value): sent.append(value)
        case .takeCopy:
            if let started {
                self.started = nil
                await withCheckedContinuation { held = $0; started.fulfill() }
            }
            defer { packet = Data() }
            return packet
        case .relay(let enabled):
            leases.append(enabled)
            if enabled && leases.count > 1 { restarted?.fulfill(); restarted = nil }
        default: throw DeviceStore.Failure.operation
        }
        return Data()
    }
    func run(_ action: DeviceStore.Action, peers: [String]) throws -> DeviceStore.Update { throw DeviceStore.Failure.storage }
    func poll(peers: [String]) throws -> DeviceStore.Update { throw DeviceStore.Failure.storage }
    func close() throws {}
}

final class ClipboardTests: XCTestCase {
    @MainActor
    func testOnlyExplicitForegroundRequestsReadTextAndTogglingDoesNotRetry() async throws {
        let suite = "ClipboardTests." + UUID().uuidString
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let board = TestBoard()
        let store = TestTransport()
        let model = SampleModel(store: store, board: board, relayPreferences: defaults)
        model.observe(.active)
        defer { model.observe(.inactive) }
        XCTAssertEqual(model.requestPasteAccess(), .unavailable)
        model.setRelay(true)
        XCTAssertEqual(board.pasteAttempts, 0)
        model.observe(.inactive)
        XCTAssertEqual(model.requestPasteAccess(), .unavailable)
        XCTAssertEqual(board.pasteAttempts, 0)
        model.observe(.active)
        board.allowPaste = false
        board.beforePaste = { model.observe(.inactive) }
        XCTAssertEqual(model.requestPasteAccess(), .unavailable)
        board.beforePaste = nil
        model.observe(.active)
        model.setRelay(false)
        model.setRelay(true)
        XCTAssertEqual(model.requestPasteAccess(), .alreadyTried)
        XCTAssertEqual(board.pasteAttempts, 1)
        board.allowPaste = true
        board.version += 1
        XCTAssertEqual(model.requestPasteAccess(), .readText)
        XCTAssertEqual(board.pasteAttempts, 2)
        XCTAssertEqual(board.reads, 0)
        XCTAssertEqual(board.writes, 0)
        let sent = await store.sent
        XCTAssertTrue(sent.isEmpty)
    }

    @MainActor
    func testManualPasteClaimsBeforePromptAndNeverRelaysTheTestCopy() async throws {
        for allowed in [false, true] {
            let board = TestBoard()
            let sampler = ClipboardSampler(board: board)
            let store = TestTransport()
            let old = board.version
            board.version += 1
            board.allowPaste = allowed
            board.beforePaste = {
                XCTAssertEqual(sampler.requestPasteAccess(), .alreadyTried)
                board.active = false
            }
            XCTAssertEqual(sampler.requestPasteAccess(), allowed ? .readText : .unavailable)
            board.beforePaste = nil
            board.active = true
            var cursor = old
            for _ in 0..<4 {
                cursor = try await sampler.sample(version: cursor, using: store)
                XCTAssertEqual(sampler.requestPasteAccess(), .alreadyTried)
            }
            XCTAssertEqual(cursor, board.version)
            XCTAssertEqual(board.pasteAttempts, 1)
            XCTAssertEqual(board.reads, 0)
            let sent = await store.sent
            XCTAssertTrue(sent.isEmpty)
            board.version += 1
            board.contents = ClipboardValue(kind: "text", bytes: Data("next".utf8))
            _ = try await sampler.sample(version: cursor, using: store)
            let updated = await store.sent
            XCTAssertEqual(updated, [board.contents])
            XCTAssertEqual(board.reads, 1)
        }
    }

    @MainActor
    func testAutomaticReadAndManualRequestShareTheSameClaim() async throws {
        let board = TestBoard()
        let sampler = ClipboardSampler(board: board)
        let store = TestTransport()
        let old = board.version
        board.version += 1
        board.beforeRead = { XCTAssertEqual(sampler.requestPasteAccess(), .alreadyTried) }
        _ = try await sampler.sample(version: old, using: store)
        board.beforeRead = nil
        XCTAssertEqual(sampler.requestPasteAccess(), .alreadyTried)
        XCTAssertEqual(board.reads, 1)
        XCTAssertEqual(board.pasteAttempts, 0)
    }

    @MainActor
    func testPasteRequestSkipsImagesAndAbandonsChangedOrInactiveClipboard() async throws {
        let board = TestBoard()
        let sampler = ClipboardSampler(board: board)
        let store = TestTransport()
        let old = board.version
        board.version += 1
        board.textAvailable = false
        board.contents = ClipboardValue(kind: "png", bytes: Data([1]))
        XCTAssertEqual(sampler.requestPasteAccess(), .noText)
        XCTAssertEqual(board.reads, 0)
        _ = try await sampler.sample(version: old, using: store)
        let sent = await store.sent
        XCTAssertEqual(sent, [board.contents])
        board.textAvailable = true
        board.version += 1
        board.beforeTextCheck = { board.version += 1 }
        XCTAssertEqual(sampler.requestPasteAccess(), .unavailable)
        board.beforeTextCheck = { board.active = false }
        XCTAssertEqual(sampler.requestPasteAccess(), .unavailable)
        board.beforeTextCheck = nil
        XCTAssertEqual(sampler.requestPasteAccess(), .unavailable)
        XCTAssertEqual(board.pasteAttempts, 0)
        board.active = true
        XCTAssertEqual(sampler.requestPasteAccess(), .readText)
        XCTAssertEqual(board.pasteAttempts, 1)
    }

    @MainActor
    func testPasteRequestDuringReceiveCannotReplayEitherCopy() async throws {
        let board = TestBoard()
        let sampler = ClipboardSampler(board: board)
        let store = TestTransport()
        let waiting = expectation(description: "Receive pending")
        await store.queue(Data([1, 42]), pause: waiting)
        let receive = Task { try await sampler.sample(version: board.version, using: store) }
        await fulfillment(of: [waiting], timeout: 3)
        board.version += 1
        XCTAssertEqual(sampler.requestPasteAccess(), .readText)
        await store.resume()
        let old = try await receive.value
        let current = try await sampler.sample(version: old, using: store)
        XCTAssertEqual(current, board.version)
        XCTAssertEqual(board.pasteAttempts, 1)
        XCTAssertEqual(board.reads, 0)
        XCTAssertEqual(board.writes, 0)
        let sent = await store.sent
        XCTAssertTrue(sent.isEmpty)
    }

    @MainActor
    func testOnlyNewCopiesAndNoEcho() async throws {
        let board = TestBoard()
        let store = TestTransport()
        let sampler = ClipboardSampler(board: board)
        var version = try await sampler.sample(version: board.version, using: store)
        XCTAssertEqual(board.reads, 0)
        let local = ClipboardValue(kind: "text", bytes: Data("fresh".utf8))
        board.contents = local
        board.version += 1
        version = try await sampler.sample(version: version, using: store)
        await store.queue(Data([1]) + Data("from peer".utf8))
        version = try await sampler.sample(version: version, using: store)
        XCTAssertEqual(board.contents.bytes, Data("from peer".utf8))
        XCTAssertEqual(board.writes, 1)
        version = try await sampler.sample(version: version, using: store)
        board.contents = .unsupported
        board.version += 1
        version = try await sampler.sample(version: version, using: store)
        XCTAssertEqual(board.reads, 2)
        let sent = await store.sent
        XCTAssertEqual(sent, [local, .unsupported])
        board.beforeRead = { board.version += 1 }
        board.version += 1
        let rejected = try await sampler.sample(version: version, using: store)
        let after = await store.sent
        XCTAssertEqual(rejected, version)
        XCTAssertEqual(after, sent)
    }

    @MainActor
    func testDeniedGenerationIsNotReadAgainAfterPermissionSheet() async throws {
        let board = TestBoard()
        let sampler = ClipboardSampler(board: board)
        let store = TestTransport()
        let initial = board.version
        board.version += 1
        board.contents = .unsupported
        board.beforeRead = { board.active = false }
        _ = try await sampler.sample(version: initial, using: store)
        board.active = true
        board.beforeRead = nil
        // Even if the interrupted loop retained its old cursor, do not
        // trigger another user decision for the same pasteboard change.
        var cursor = initial
        for _ in 0..<12 {
            cursor = try await sampler.sample(version: cursor, using: store)
        }
        XCTAssertEqual(board.reads, 1)
        XCTAssertEqual(cursor, board.version)
        let beforeCopy = await store.sent
        XCTAssertTrue(beforeCopy.isEmpty)

        board.version += 1
        let newCopy = ClipboardValue(kind: "text", bytes: Data("next".utf8))
        board.contents = newCopy
        _ = try await sampler.sample(version: cursor, using: store)
        XCTAssertEqual(board.reads, 2)
        let afterCopy = await store.sent
        XCTAssertEqual(afterCopy, [newCopy])
    }

    @MainActor
    func testUnavailableCopyFencesOnceWithoutRetryingItsContents() async throws {
        let board = TestBoard()
        let sampler = ClipboardSampler(board: board)
        let store = TestTransport()
        let previous = board.version
        board.version += 1
        board.contents = .unsupported
        for _ in 0..<4 {
            _ = try await sampler.sample(version: previous, using: store)
        }
        XCTAssertEqual(board.reads, 1)
        let sent = await store.sent
        XCTAssertEqual(sent, [.unsupported])
    }

    @MainActor
    func testLateReplyCannotReplaceANewerCopyOrWriteWhenInactive() async throws {
        for deactivate in [true, false] {
            let board = TestBoard()
            let store = TestTransport()
            let gate = expectation(description: "Waiting for relay")
            await store.queue(Data([2, 3]), pause: gate)
            let sampler = ClipboardSampler(board: board)
            let run = Task { try await sampler.sample(version: board.version, using: store) }
            await fulfillment(of: [gate], timeout: 3)
            if deactivate { board.active = false }
            else { board.version += 1 }
            await store.resume()
            _ = try await run.value
            XCTAssertEqual(board.writes, 0)
        }
    }
}

extension ClipboardTests {
    @MainActor
    func testReturningWithTextAfterAnEmptyClipboardRequiresAnotherTap() async {
        let board = TestBoard()
        board.textAvailable = false
        let relay = ClipboardRelay(board: board)
        let store = TestTransport()
        let started = expectation(description: "Initial baseline")
        await store.queue(Data(), pause: started)
        relay.update(id: "local", using: store) { XCTFail("Initial relay failed") }
        await fulfillment(of: [started], timeout: 3)
        XCTAssertEqual(relay.requestPasteAccess(), .noText)

        board.active = false
        relay.update(id: nil, using: store) {}
        board.textAvailable = true
        board.version += 1
        let returned = expectation(description: "New foreground baseline")
        await store.queue(Data(), pause: returned)
        board.active = true
        relay.update(id: "local", using: store) { XCTFail("Resumed relay failed") }
        await store.resume()
        await fulfillment(of: [returned], timeout: 3)
        XCTAssertEqual(board.reads, 0)
        XCTAssertEqual(board.pasteAttempts, 0)
        XCTAssertEqual(relay.requestPasteAccess(), .readText)
        XCTAssertEqual(board.pasteAttempts, 1)
        relay.update(id: nil, using: store) {}
        await store.resume()
        let sent = await store.sent
        XCTAssertTrue(sent.isEmpty)
    }

    @MainActor
    func testSwitchingSessionsDropsDelayedRepliesAndSkipsExistingContents() async {
        let board = TestBoard()
        let store = TestTransport()
        let relay = ClipboardRelay(board: board)
        let gate = expectation(description: "Receiving old session")
        let restarted = expectation(description: "Opened replacement")
        await store.signalRestart(restarted)
        await store.queue(Data([1, 42]), pause: gate)
        relay.update(id: "first", using: store) { XCTFail("First session failed") }
        await fulfillment(of: [gate], timeout: 3)
        relay.update(id: nil, using: store) {}
        board.version += 1
        relay.update(id: "second", using: store) { XCTFail("Replacement session failed") }
        await store.resume()
        await fulfillment(of: [restarted], timeout: 3)
        let states = await store.leases
        XCTAssertEqual(states, [true, false, true])
        let sent = await store.sent
        XCTAssertTrue(sent.isEmpty)
        XCTAssertEqual(board.reads, 0)
        XCTAssertEqual(board.writes, 0)
        relay.update(id: nil, using: store) {}
    }
}
