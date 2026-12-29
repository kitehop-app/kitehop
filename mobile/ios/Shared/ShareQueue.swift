import Foundation

// The extension sees only presentation metadata and an opaque audience token.
// Delivery must resolve that token against a new directory in the main app.
struct ShareRoute: Codable, Equatable, Sendable {
    let owner: String
    let room: String
    let audience: String
}

struct ShareTarget: Codable, Identifiable, Equatable, Sendable {
    let route: ShareRoute
    var id: String { route.audience }
    let title: String
    let symbol: String
    let count: Int
}

struct ShareQueue: Sendable {
    static let group = "group.app.kitehop.mobile.sample"
    enum Failure: Error { case unavailable, targetChanged, invalidItem }

    enum Payload: Sendable {
        case text(String)
        case file(URL)
    }

    struct Entry: Identifiable, Equatable, Sendable {
        let id: UUID
        let route: ShareRoute
        var target: String { route.audience }
        let sending: Bool
    }

    private let root: URL
    private var index: URL { root.appendingPathComponent("targets.json") }
    private var files: FileManager { .default }

    static func current() throws -> ShareQueue {
        guard let base = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: group) else {
            throw Failure.unavailable
        }
        return try ShareQueue(container: base)
    }

    init(container: URL) throws {
        var directory = container.appendingPathComponent("Shares", isDirectory: true)
        try Self.create(directory)
        var attributes = URLResourceValues()
        attributes.isExcludedFromBackup = true
        try directory.setResourceValues(attributes)
        root = directory
    }

    private static func create(_ directory: URL) throws {
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true,
            attributes: [.protectionKey: FileProtectionType.complete, .posixPermissions: 0o700])
    }

    func targets() throws -> [ShareTarget] {
        guard files.fileExists(atPath: index.path) else { return [] }
        let data = try Data(contentsOf: index)
        // A stale index cannot authorize a share. The app replaces it from
        // live memberships on the next scan.
        do { return try JSONDecoder().decode([ShareTarget].self, from: data) }
        catch is DecodingError { return [] }
    }

    func publish(_ targets: [ShareTarget]) throws {
        try JSONEncoder().encode(targets).write(to: index, options: [.atomic, .completeFileProtection])
    }

    private func path(_ id: UUID, sending: Bool) -> URL {
        root.appendingPathComponent(id.uuidString + (sending ? ".sending" : ".ready"), isDirectory: true)
    }

    private func path(_ entry: Entry) -> URL { path(entry.id, sending: entry.sending) }

    private func regular(_ source: URL) throws {
        let values = try source.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey])
        guard source.isFileURL, values.isRegularFile == true, values.isSymbolicLink == false else {
            throw Failure.invalidItem
        }
    }

    @discardableResult
    func enqueue(_ payload: Payload, for target: ShareTarget) throws -> UUID {
        let id = UUID()
        let temporary = root.appendingPathComponent(id.uuidString + ".staging", isDirectory: true)
        try Self.create(temporary)
        defer { try? files.removeItem(at: temporary) }
        switch payload {
        case .text(let text):
            guard text.utf8.count <= 1 << 20, !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
                throw Failure.invalidItem
            }
            try Data(text.utf8).write(to: temporary.appendingPathComponent("text"), options: .completeFileProtection)
        case .file(let source):
            // An external file URL must not name an existing item in our own inbox.
            guard !source.resolvingSymlinksInPath().path.hasPrefix(root.resolvingSymlinksInPath().path + "/") else {
                throw Failure.invalidItem
            }
            try regular(source)
            let folder = temporary.appendingPathComponent("file", isDirectory: true)
            try Self.create(folder)
            let destination = folder.appendingPathComponent(source.lastPathComponent)
            try files.copyItem(at: source, to: destination)
            try regular(destination)
            try files.setAttributes([.protectionKey: FileProtectionType.complete], ofItemAtPath: destination.path)
        }
        try JSONEncoder().encode(target.route).write(to: temporary.appendingPathComponent("target"), options: .completeFileProtection)
        guard try targets().contains(target) else { throw Failure.targetChanged }
        // Publish as one directory, never a partial file or a title-only request.
        try files.moveItem(at: temporary, to: path(id, sending: false))
        return id
    }

    func entries() throws -> [Entry] {
        let contents = try files.contentsOfDirectory(at: root, includingPropertiesForKeys: [.creationDateKey])
        return try contents.compactMap { url -> (Entry, Date)? in
            guard let id = UUID(uuidString: url.deletingPathExtension().lastPathComponent) else { return nil }
            switch url.pathExtension {
            case "staging", "done":
                if url.pathExtension == "done" ||
                    ((try? url.resourceValues(forKeys: [.creationDateKey]).creationDate) ?? .distantFuture)
                    < Date().addingTimeInterval(-86400) {
                    try? files.removeItem(at: url)
                }
                return nil
            case "ready", "sending":
                // Never infer a recipient or remove a payload we cannot
                // identify. Isolate the entry and retry after the next scan.
                guard let route = try? self.route(in: url) else { return nil }
                let created = try url.resourceValues(forKeys: [.creationDateKey]).creationDate ?? .distantFuture
                return (Entry(id: id, route: route, sending: url.pathExtension == "sending"), created)
            default: return nil
            }
        }.sorted { $0.1 < $1.1 }.map(\.0)
    }

    private func route(in folder: URL) throws -> ShareRoute {
        try JSONDecoder().decode(ShareRoute.self, from: Data(contentsOf: folder.appendingPathComponent("target")))
    }

    // After a crash there is no safe way to distinguish a committed write
    // from a failed one. Never automatically replay an attempted delivery.
    func claim(_ entry: Entry) throws -> Entry {
        guard !entry.sending, try route(in: path(entry)) == entry.route else { throw Failure.invalidItem }
        let claimed = Entry(id: entry.id, route: entry.route, sending: true)
        try files.moveItem(at: path(entry), to: path(claimed))
        return claimed
    }

    func payload(_ entry: Entry) throws -> Payload {
        let folder = path(entry)
        let text = folder.appendingPathComponent("text")
        if files.fileExists(atPath: text.path) {
            try regular(text)
            return .text(try String(contentsOf: text, encoding: .utf8))
        }
        let items = try files.contentsOfDirectory(at: folder.appendingPathComponent("file"), includingPropertiesForKeys: nil)
        guard items.count == 1, let file = items.first else { throw Failure.invalidItem }
        try regular(file)
        return .file(file)
    }

    func finish(_ entry: Entry) throws {
        let done = root.appendingPathComponent(entry.id.uuidString + ".done", isDirectory: true)
        try files.moveItem(at: path(entry), to: done)
        try? files.removeItem(at: done)
    }
}
