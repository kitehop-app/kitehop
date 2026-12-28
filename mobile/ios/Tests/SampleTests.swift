import XCTest
import Security
import Darwin
@testable import KiteHopSample

final class SampleTests: XCTestCase {
    func testNativeKeychainAndSQLite() async throws {
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        let service = "app.kitehop.test." + UUID().uuidString
        let keys = KeychainStore(service: service)
        let store = DeviceStore(directory: folder, keys: keys)
        addTeardownBlock {
            defer {
                try? FileManager.default.removeItem(at: folder)
                let query: [CFString: Any] = [kSecClass: kSecClassGenericPassword, kSecAttrService: service]
                SecItemDelete(query as CFDictionary)
            }
            try await store.close()
        }
        XCTAssertEqual(keys.read("probe"), "missing")
        XCTAssertTrue(keys.write("probe", value: "test one"))
        XCTAssertTrue(keys.write("probe", value: "test two"))
        XCTAssertEqual(keys.read("probe"), "test two")
        XCTAssertEqual(keys.remove("probe"), 1)
        XCTAssertEqual(keys.remove("probe"), 0)
        let before = try await store.run(.open, peers: []).snapshot
        XCTAssertEqual(before.id.count, 64)
        XCTAssertTrue((1...65535).contains(before.port))
        XCTAssertFalse(before.grouped)
        XCTAssertEqual(before.online, 0)
        let update = try await store.run(.reopen(nil), peers: [])
        XCTAssertEqual(update.snapshot.id, before.id)
        XCTAssertEqual(update.check?.result, .identityOnly)
    }

    func testOnlyMatchingInboundTextCanPass() {
        let incoming = SampleMessage(id: "message", author: "desktop", text: "é")
        func state(_ message: SampleMessage, device: String = "mobile") -> Snapshot {
            Snapshot(id: device, port: 1, grouped: true, online: 1, pending: false, step: "joined",
                     code: "", token: "", error: "", messages: [message])
        }
        let before = state(incoming)
        func result(_ after: Snapshot) -> ReopenCheck.Result {
            ReopenCheck(before: before, after: after, message: incoming).result
        }
        XCTAssertEqual(result(before), .matched)
        XCTAssertEqual(result(state(incoming, device: "other")), .changedIdentity)
        for changed in [
            SampleMessage(id: "another", author: "desktop", text: "é"),
            SampleMessage(id: "message", author: "other", text: "é"),
            SampleMessage(id: "message", author: "desktop", text: "e\u{301}")
        ] {
            XCTAssertEqual(result(state(changed)), .missingMessage)
        }
        let local = SampleMessage(id: "message", author: "mobile", text: "é")
        let truncated = SampleMessage(id: "message", author: "desktop", text: String(repeating: "x", count: 4093))
        XCTAssertFalse(state(local).canVerify(local))
        XCTAssertFalse(state(truncated).canVerify(truncated))
    }

    func testBonjourEndpoints() {
        var v4 = sockaddr_in()
        v4.sin_family = sa_family_t(AF_INET)
        v4.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        XCTAssertEqual(inet_pton(AF_INET, "192.0.2.4", &v4.sin_addr), 1)
        let data = withUnsafeBytes(of: &v4) { Data($0) }
        let local = LocalSubnet(address: [192, 0, 2, 8], mask: [255, 255, 255, 0], index: 1)
        XCTAssertTrue(LocalSubnet.accepts(data, on: [local]))
        XCTAssertFalse(LocalSubnet.accepts(data.prefix(8), on: [local]))
        var malformed = data
        malformed[1] = UInt8(AF_LINK)
        XCTAssertFalse(LocalSubnet.accepts(malformed, on: [local]))
        malformed[1] = UInt8(AF_INET)
        malformed[0] = 8
        XCTAssertFalse(LocalSubnet.accepts(malformed, on: [local]))
        XCTAssertFalse(LocalSubnet.accepts(Data(), on: [local]))
        XCTAssertEqual(Bonjour.endpoint(address: data, port: 38512), "192.0.2.4:38512")
        XCTAssertNil(Bonjour.endpoint(address: data, port: 0))
        XCTAssertNil(Bonjour.endpoint(address: Data(), port: 38512))
        var v6 = sockaddr_in6()
        v6.sin6_family = sa_family_t(AF_INET6)
        v6.sin6_len = UInt8(MemoryLayout<sockaddr_in6>.size)
        XCTAssertEqual(inet_pton(AF_INET6, "2001:db8::8", &v6.sin6_addr), 1)
        let six = withUnsafeBytes(of: &v6) { Data($0) }
        XCTAssertEqual(Bonjour.endpoint(address: six, port: 49731), "[2001:db8::8]:49731")
    }
}

extension SampleTests {
    func testOnlyOnLinkBonjourCandidates() {
        let local = LocalSubnet(address: [192, 0, 2, 4], mask: [255, 255, 255, 0], index: 7)
        XCTAssertTrue(local.contains([192, 0, 2, 50], scope: 0))
        XCTAssertFalse(local.contains([192, 0, 2, 4], scope: 0))
        XCTAssertFalse(local.contains([192, 0, 3, 50], scope: 0))
        let prefix: [UInt8] = [0xfe, 0x80] + Array(repeating: 0, count: 13)
        let mask = [UInt8](repeating: 255, count: 8) + [UInt8](repeating: 0, count: 8)
        let link = LocalSubnet(address: prefix + [1], mask: mask, index: 6)
        XCTAssertTrue(link.contains(prefix + [2], scope: 6))
        XCTAssertFalse(link.contains(prefix + [2], scope: 7))
        XCTAssertFalse(link.contains(prefix + [2], scope: 0))
        var embedded = prefix + [1]
        embedded[3] = 6
        let darwin = LocalSubnet(address: embedded, mask: mask, index: 6)
        XCTAssertTrue(darwin.contains(prefix + [2], scope: 6))
        XCTAssertFalse(darwin.contains(prefix + [1], scope: 6))
        XCTAssertFalse(darwin.contains(prefix + [2], scope: 7))
    }
}

extension SampleTests {
    func testManualDestinationIsIndependentOfDiscovery() throws {
        enum Rejected: Error { case address }
        let target = "192.0.2.5:45678"
        var calls: [String] = []
        func install(_ list: String) throws {
            calls.append(list)
            if list.contains("invalid") { throw Rejected.address }
        }

        var candidates = PeerCandidates()
        try candidates.refresh([target], install: install)
        try candidates.refresh([target], install: install)
        try candidates.select(target, install: install)
        try candidates.select(target, install: install)
        XCTAssertEqual(calls, [target, target, target])

        XCTAssertThrowsError(try candidates.refresh(["invalid"], install: install))
        try candidates.select(target, install: install)
        XCTAssertEqual(calls.last, target)
        XCTAssertThrowsError(try candidates.select(target + "\ninvalid", install: install))
        XCTAssertEqual(calls.last, target)

        candidates.opened()
        XCTAssertThrowsError(try candidates.refresh(["invalid"], install: install))
        XCTAssertEqual(calls.suffix(2), [target + "\ninvalid", target])
        try candidates.refresh([target, "192.0.2.7:45678"], install: install)
        XCTAssertEqual(calls.last, target + "\n192.0.2.7:45678")
    }

    @MainActor
    func testCloseWaitsForOpeningAndPrecedesForegroundReopen() async {
        let work = DeviceWork()
        var events: [String] = []
        var release: CheckedContinuation<Void, Never>?
        var finished: Task<Void, Never>?
        await withCheckedContinuation { (started: CheckedContinuation<Void, Never>) in
            work.enqueue {
                events.append("opening")
                await withCheckedContinuation { paused in
                    release = paused
                    started.resume()
                }
                events.append("opened")
            }
            work.enqueue {
                events.append("closing")
                await Task.yield()
                events.append("closed")
            }
            finished = work.enqueue { events.append("reopened") }
        }
        XCTAssertEqual(events, ["opening"])
        release?.resume()
        await finished?.value
        XCTAssertEqual(events, ["opening", "opened", "closing", "closed", "reopened"])
    }
}

extension SampleTests {
    func testRejectedDiscoveryPreservesOnlyStillEligibleTargets() throws {
        enum Rejected: Error { case badTarget }
        for explicit in [false, true] {
            var candidates = PeerCandidates()
            var calls: [String] = []
            func install(_ list: String) throws {
                calls.append(list)
                if list.contains("invalid") { throw Rejected.badTarget }
            }
            let manual = "192.0.2.7:45873"
            let live = "192.0.2.8:45873"
            let removed = "192.0.2.9:45873"
            let prefix = explicit ? manual + "\n" : ""
            if explicit { try candidates.select(manual, install: install) }
            try candidates.refresh([live], install: install)
            calls.removeAll()
            XCTAssertThrowsError(try candidates.refresh([live, "invalid"], install: install))
            XCTAssertEqual(calls, [prefix + live + "\ninvalid"])

            try candidates.refresh([live, removed], install: install)
            calls.removeAll()
            XCTAssertThrowsError(try candidates.refresh([live, "invalid"], install: install))
            XCTAssertEqual(calls, [prefix + live + "\ninvalid", prefix + live])
            calls.removeAll()
            XCTAssertThrowsError(try candidates.refresh(["invalid"], install: install))
            XCTAssertEqual(calls, [prefix + "invalid", explicit ? manual : ""])

            if explicit {
                candidates.opened()
                calls.removeAll()
                XCTAssertThrowsError(try candidates.refresh([]) {
                    calls.append($0)
                    throw Rejected.badTarget
                })
                XCTAssertEqual(calls, [manual])
            }
        }
    }

    private func ipv6(_ address: String, scope: UInt32 = 0) -> Data {
        var raw = sockaddr_in6()
        raw.sin6_len = UInt8(MemoryLayout<sockaddr_in6>.size)
        raw.sin6_family = sa_family_t(AF_INET6)
        raw.sin6_scope_id = scope
        XCTAssertEqual(inet_pton(AF_INET6, address, &raw.sin6_addr), 1)
        return withUnsafeBytes(of: &raw) { Data($0) }
    }

    func testDiscoveryDropsOwnAndExpiredAddresses() throws {
        let prefix: [UInt8] = [0x20, 1, 0x0d, 0xb8] + Array(repeating: 0, count: 11)
        let mask = [UInt8](repeating: 255, count: 8) + [UInt8](repeating: 0, count: 8)
        let networks = [1, 2].map { LocalSubnet(address: prefix + [UInt8($0)], mask: mask, index: 3) }
        XCTAssertFalse(LocalSubnet.accepts(ipv6("2001:db8::1"), on: networks))
        XCTAssertFalse(LocalSubnet.accepts(ipv6("2001:db8::2"), on: networks))
        let remote = ipv6("2001:db8::3")
        let expected = "[2001:db8::3]:47111"
        var addresses = BonjourAddresses()
        addresses.replace("one", port: 47111, addresses: [remote])
        XCTAssertEqual(addresses.current(on: networks), [expected])
        let other = LocalSubnet(address: [192, 0, 2, 1], mask: [255, 255, 255, 0], index: 3)
        XCTAssertEqual(addresses.current(on: [other]), [])
        XCTAssertEqual(addresses.current(on: networks), []) // no resurrection without a fresh resolve
        addresses.replace("one", port: 47111, addresses: [remote])
        addresses.replace("two", port: 47111, addresses: [remote])
        addresses.remove("one")
        XCTAssertEqual(addresses.current(on: networks), [expected])
        addresses.remove("two")
        XCTAssertEqual(addresses.current(on: networks), [])
    }

    func testScopedAndNonRoutableEndpoints() throws {
        let scoped = try XCTUnwrap(Bonjour.endpoint(address: ipv6("fe80::4", scope: 1), port: 8000))
        XCTAssertTrue(scoped.hasPrefix("[fe80::4%") && scoped.hasSuffix("]:8000"))
        for host in ["::1", "::"] {
            XCTAssertNil(Bonjour.endpoint(address: ipv6(host), port: 8000))
        }
        for host in ["127.0.0.1", "127.3.4.5", "0.0.0.0"] {
            var raw = sockaddr_in()
            raw.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
            raw.sin_family = sa_family_t(AF_INET)
            XCTAssertEqual(inet_pton(AF_INET, host, &raw.sin_addr), 1)
            XCTAssertNil(Bonjour.endpoint(address: withUnsafeBytes(of: &raw) { Data($0) }, port: 8000))
        }
    }

    @MainActor
    func testReadFailureRequiresExplicitReopen() async {
        let closed = expectation(description: "Failed read closes the database")
        let store = FailingSampleStore(closed: closed)
        let model = SampleModel(store: store)
        model.observe(.active)
        defer { model.observe(.inactive) }
        model.perform(.open)
        await fulfillment(of: [closed], timeout: 5)
        XCTAssertNil(model.status)
        XCTAssertNil(model.sentID)
        XCTAssertNil(model.check)
        XCTAssertFalse(model.peerError)
        XCTAssertNotNil(model.problem)
        model.observe(.inactive)
        model.observe(.active)
        XCTAssertFalse(model.busy)
        XCTAssertNotNil(model.problem)
        let opens = await store.opens
        XCTAssertEqual(opens, 1)
    }
}

private actor FailingSampleStore: SampleStore {
    private let closed: XCTestExpectation
    private(set) var opens = 0

    init(closed: XCTestExpectation) { self.closed = closed }

    func run(_ action: DeviceStore.Action, peers: [String]) throws -> DeviceStore.Update {
        opens += 1
        // Port zero prevents the synthetic session from starting Bonjour.
        let snapshot = Snapshot(id: "test", port: 0, grouped: true, online: 0, pending: false,
                                step: "joined", code: "", token: "", error: "", messages: [])
        return DeviceStore.Update(snapshot: snapshot, sentID: "sent",
                                  check: ReopenCheck(before: snapshot, after: snapshot, message: nil),
                                  peerError: true)
    }

    func poll(peers: [String]) throws -> DeviceStore.Update { throw DeviceStore.Failure.storage }
    func exchange(_ request: DeviceRequest) throws -> Data { throw DeviceStore.Failure.storage }
    func close() throws { closed.fulfill() }
}
