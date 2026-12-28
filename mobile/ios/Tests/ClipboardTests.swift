import XCTest
@testable import KiteHopSample

@MainActor
private final class TestBoard: RelayBoard {
    var active = true
    var version = 7
    var contents = ClipboardValue(kind: "text", bytes: Data("prior".utf8))
    var beforeRead: (() -> Void)?
    var reads = 0
    var writes = 0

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
    func testOnlyNewCopiesAndNoEcho() async throws {
        let board = TestBoard()
        let store = TestTransport()
        var version = try await ClipboardRelay.sample(board, version: board.version, using: store)
        XCTAssertEqual(board.reads, 0)
        let local = ClipboardValue(kind: "text", bytes: Data("fresh".utf8))
        board.contents = local
        board.version += 1
        version = try await ClipboardRelay.sample(board, version: version, using: store)
        await store.queue(Data([1]) + Data("from peer".utf8))
        version = try await ClipboardRelay.sample(board, version: version, using: store)
        XCTAssertEqual(board.contents.bytes, Data("from peer".utf8))
        XCTAssertEqual(board.writes, 1)
        version = try await ClipboardRelay.sample(board, version: version, using: store)
        board.contents = .unsupported
        board.version += 1
        version = try await ClipboardRelay.sample(board, version: version, using: store)
        XCTAssertEqual(board.reads, 2)
        let sent = await store.sent
        XCTAssertEqual(sent, [local, .unsupported])
        board.beforeRead = { board.version += 1 }
        board.version += 1
        let rejected = try await ClipboardRelay.sample(board, version: version, using: store)
        let after = await store.sent
        XCTAssertEqual(rejected, version)
        XCTAssertEqual(after, sent)
    }

    @MainActor
    func testLateReplyCannotReplaceANewerCopyOrWriteWhenInactive() async throws {
        for deactivate in [true, false] {
            let board = TestBoard()
            let store = TestTransport()
            let gate = expectation(description: "Waiting for relay")
            await store.queue(Data([2, 3]), pause: gate)
            let run = Task { try await ClipboardRelay.sample(board, version: board.version, using: store) }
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
