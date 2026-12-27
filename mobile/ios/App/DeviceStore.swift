import Core
import Foundation

protocol SampleStore: Actor {
    func close() throws
    func poll(peers: [String]) throws -> DeviceStore.Update
    func run(_ action: DeviceStore.Action, peers: [String]) throws -> DeviceStore.Update
}

// Serialize every Go call off the main actor, especially SQLite open/close.
// No Go object or key material is exposed to the view.
actor DeviceStore: SampleStore {
    enum Action: Sendable {
        case open
        case pair(address: String, name: String)
        case checkPairing(name: String)
        case confirm(token: String, accept: Bool)
        case cancel
        case connect(String)
        case send(String)
        case reopen(SampleMessage?)
    }

    struct Update: Sendable {
        let snapshot: Snapshot
        var sentID: String?
        var check: ReopenCheck?
        var peerError = false
    }

    enum Failure: Error { case storage, address, operation, stale }

    private let keys: KeychainStore
    private let directory: URL?

    init(directory: URL? = nil, keys: KeychainStore = KeychainStore()) {
        self.directory = directory
        self.keys = keys
    }
    private var device: CoreDevice?
    private var candidates = PeerCandidates()

    private func open() throws -> CoreDevice {
        if let device { return device }
        let files = FileManager.default
        var dir = try directory ?? files.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                appropriateFor: nil, create: true)
            .appendingPathComponent("KiteHop", isDirectory: true)
        try files.createDirectory(at: dir, withIntermediateDirectories: true,
                                  attributes: [.protectionKey: FileProtectionType.complete, .posixPermissions: 0o700])
        var resources = URLResourceValues()
        resources.isExcludedFromBackup = true
        try dir.setResourceValues(resources)
        var error: NSError?
        guard let instance = CoreOpen(dir.path, keys, &error) else { throw Failure.storage }
        device = instance
        candidates.opened()
        return instance
    }

    func close() throws {
        guard let instance = device else { return }
        device = nil
        try instance.close()
    }

    private func read(_ instance: CoreDevice) throws -> Snapshot {
        var error: NSError?
        let raw = instance.snapshot(&error)
        guard error == nil else { throw Failure.storage }
        return try JSONDecoder().decode(Snapshot.self, from: Data(raw.utf8))
    }

    private func select(_ address: String, on instance: CoreDevice) throws {
        do { try candidates.select(address) { try instance.setPeers($0) } }
        catch { throw Failure.address }
    }

    func poll(peers: [String]) throws -> Update {
        guard let device else { throw Failure.storage }
        var update = Update(snapshot: try read(device))
        do { try candidates.refresh(peers) { try device.setPeers($0) } }
        catch { update.peerError = true }
        return update
    }

    func run(_ action: Action, peers: [String]) throws -> Update {
        let instance: CoreDevice
        if case .open = action {
            instance = try open()
        } else if let device {
            instance = device
        } else {
            throw Failure.storage
        }
        var sentID: String?
        switch action {
        case .open:
            return try poll(peers: peers)
        case let .pair(address, name):
            try select(address, on: instance)
            try instance.join(address, name: name)
        case let .checkPairing(name):
            try instance.join("", name: name)
        case let .confirm(token, accept):
            try instance.confirm(token, accept: accept)
        case .cancel:
            instance.cancel()
        case let .connect(address):
            try select(address, on: instance)
        case let .send(text):
            var error: NSError?
            sentID = instance.send(text, error: &error)
            guard error == nil else { throw Failure.operation }
        case let .reopen(message):
            let before = try read(instance)
            guard !before.pairing, message.map(before.canVerify) ?? true else { throw Failure.stale }
            try close()
            // Check durable state before reinjecting discovery candidates.
            let after = try read(open())
            return Update(snapshot: after, check: ReopenCheck(before: before, after: after, message: message))
        }
        return Update(snapshot: try read(instance), sentID: sentID)
    }
}
