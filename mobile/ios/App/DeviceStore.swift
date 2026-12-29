import Core
import Foundation

protocol SampleStore: Actor {
    func close() throws
    func exchange(_ request: DeviceRequest) async throws -> Data
    func poll(peers: [String]) throws -> DeviceStore.Update
    func run(_ action: DeviceStore.Action, peers: [String]) throws -> DeviceStore.Update
}

// Serialize every Go call off the main actor, especially SQLite open/close.
// No Go object or key material is exposed to the view.
actor DeviceStore: SampleStore {
    enum Action: Sendable {
        case open
        case acknowledge(String)
        case add(name: String, history: String)
        case digits(token: String, value: String)
        case nearby(name: String, restore: Bool = false)
        case pair(address: String, name: String, restore: Bool = false)
        case checkPairing(name: String)
        case confirm(token: String, accept: Bool)
        case cancel
        case connect(String)
        case send(String)
        case reopen(SampleMessage?)
    }

    struct Update: Sendable {
        let snapshot: Snapshot
        var directory: ChatDirectory?
        var sentID: String?
        var check: ReopenCheck?
        var peerError = false
    }

    enum Failure: Error { case storage, address, operation, staleMessage }

    private let keys: KeychainStore
    private let directory: URL?

    init(directory: URL? = nil, keys: KeychainStore = KeychainStore()) {
        self.directory = directory
        self.keys = keys
    }
    private var device: CoreDevice?
    private var previous: ChatDirectory?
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
        previous = nil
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

    // The primary identity can commit before its new membership snapshot
    // becomes readable. Keep the pairing progress, never a partial directory.
    static func polledDirectory(_ read: () throws -> ChatDirectory) throws -> ChatDirectory? {
        do { return try read() }
        catch let error as NSError where error.domain == "go" && error.localizedDescription == "busy" {
            return nil
        }
    }

    func poll(peers: [String]) throws -> Update {
        guard let device else { throw Failure.storage }
        var update = Update(snapshot: try read(device), directory: try Self.polledDirectory { try directoryView() })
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
        var peerError = false
        switch action {
        case .open:
            return try poll(peers: peers)
        case let .acknowledge(token):
            try instance.acknowledgeMatch(token)
        case let .add(name, history):
            try instance.startAdd(name, history: history)
        case let .digits(token, value):
            try instance.submitDigits(token, digits: value)
        case let .nearby(name, restore):
            peerError = try !candidates.discover(peers) { try instance.setPeers($0) }
            if restore { try instance.requestRestore("", name: name) }
            else { try instance.joinNearby(name) }
        case let .pair(address, name, restore):
            try select(address, on: instance)
            if restore { try instance.requestRestore(address, name: name) }
            else { try instance.join(address, name: name) }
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
            guard !before.pairing, message.map(before.canVerify) ?? true else { throw Failure.staleMessage }
            try close()
            // Check durable state before reinjecting discovery candidates.
            let after = try read(open())
            return Update(snapshot: after, directory: try directoryView(), check: ReopenCheck(before: before, after: after, message: message))
        }
        return Update(snapshot: try read(instance), sentID: sentID, peerError: peerError)
    }
}

enum DeviceRequest: Sendable {
    case api(String, ChatInput? = nil)
    case relay(Bool)
    case deliverShare(ShareQueue, ShareQueue.Entry)
    case copy(ClipboardValue)
    case takeCopy
    case sendFile(chat: String, file: URL, caption: String)
    case export(chat: String, message: String, destination: URL)
}

extension DeviceStore {
    private func directoryView(reuseMemberships: Bool = true) throws -> ChatDirectory {
        let decoder = JSONDecoder.mobile()
        let list = try decoder.decode(ChatDirectory.List.self, from: exchange(.api("/chats")))
        guard let primary = list.chats.first(where: \.primary) else { throw Failure.storage }
        let status = try decoder.decode(DeviceStatus.self, from: exchange(.api(primary.path + "/status")))
        var directory = try ChatDirectory(chats: list.chats, status: status)
        try directory.loadMemberships(previous: reuseMemberships ? previous : nil) { chat in
            try decoder.decode(DeviceStatus.self, from: exchange(.api(chat.path + "/status")))
        }
        try Task.checkCancellation()
        previous = directory
        return directory
    }

    func exchange(_ request: DeviceRequest) throws -> Data {
        try Task.checkCancellation()
        return try perform(request)
    }

    // A share checks cancellation immediately before claiming the item.
    // Once claimed, finish the synchronous send and record its receipt.
    private func perform(_ request: DeviceRequest) throws -> Data {
        guard let device else { throw Failure.storage }
        var error: NSError?
        switch request {
        case let .deliverShare(queue, entry):
            // Check again on the service actor immediately before consuming the item.
            try queue.deliver(entry, directory: directoryView(reuseMemberships: false), send: perform)
            return Data()
        case let .relay(enabled):
            try device.setRelay(enabled)
            return Data()
        case let .copy(value):
            try device.copyNow(value.kind, data: value.bytes)
            return Data()
        case .takeCopy:
            return try device.takeCopy()
        case let .api(path, input):
            let body = try input.map { String(decoding: try JSONEncoder().encode($0), as: UTF8.self) } ?? ""
            let response = device.request(input == nil ? "GET" : "POST", path: path, body: body, error: &error)
            if let error { throw error }
            return Data(response.utf8)
        case let .sendFile(chat, file, caption):
            let id = device.sendFile(chat, path: file.path, name: safeName(file.lastPathComponent), caption: caption, error: &error)
            guard error == nil, !id.isEmpty else { throw Failure.operation }
            return try JSONEncoder().encode(["id": id])
        case let .export(chat, message, destination):
            try device.exportFile(chat, messageID: message, destinationPath: destination.path)
            return Data()
        }
    }
}
