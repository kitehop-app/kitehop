import Foundation

struct Chat: Decodable, Identifiable, Hashable, Sendable {
    let id: String
    let name: String
    let primary: Bool
    let device: String
    let grouped: Bool
    let pending: Bool
    let revision: UInt64?
    let incoming: Bool?
    let icon: String?
    let lastMessage: Message?
    let authorName: String?
    let members: [String]?
    let pendingDevices: [String]?
    var dissolved: Bool? = nil
    var canDissolve: Bool? = nil

    var isDissolved: Bool { dissolved == true }

    var title: String { primary ? String(localized: "All Devices") : name }
    var path: String { "/chats/\(id)" }
}

struct Peer: Decodable, Identifiable, Equatable, Sendable {
    let id: String
    let name: String
    let originalName: String?
    var primaryId: String? = nil
    let online: Bool
    let current: Bool
    let removed: Bool
    var active: Bool { current && !removed }
    var original: String { originalName ?? name }
    var title: String {
        let display = name.unicodeScalars.filter { !$0.properties.isBidiControl && $0.properties.generalCategory != .control }
        let cleaned = String(display).trimmingCharacters(in: .whitespacesAndNewlines)
        return cleaned.isEmpty ? String(id.prefix(12)) : cleaned
    }
}

struct DeviceStatus: Decodable, Equatable, Sendable {
    let id: String
    var devices: [Peer]
    let removed: Bool
    let preferences: Preferences?
    struct Preferences: Decodable, Equatable {
        let preview: String
        var presentation: String { ["source", "full"].contains(preview) ? preview : "private" }
    }

    func author(_ id: String) -> String {
        devices.first { $0.id == id }?.title ?? String(localized: "Other device")
    }
}

struct ChatDirectory: Equatable, Sendable {
    struct List: Decodable { let chats: [Chat] }
    let primary: Chat
    let chats: [Chat]
    var status: DeviceStatus
    var otherStatus: [String: DeviceStatus] = [:]

    mutating func loadMemberships(previous: Self?, read: (Chat) throws -> DeviceStatus) throws {
        var refreshed: [String: DeviceStatus] = [:]
        for chat in chats where !chat.primary && chat.grouped && chat.incoming != true {
            try Task.checkCancellation()
            if let previous, previous.chat(chat.id) == chat, previous.status.devices == status.devices,
               let cached = previous.otherStatus[chat.id] {
                refreshed[chat.id] = cached
            } else {
                do { refreshed[chat.id] = try read(chat) }
                catch is CancellationError { throw CancellationError() }
                catch {
                    // A changing identity can be temporarily unavailable.
                    // Keep just this chat inaccessible until the next poll.
                    continue
                }
            }
        }
        try Task.checkCancellation()
        otherStatus = refreshed
    }

    func membership(_ chat: Chat) -> DeviceStatus? {
        guard chat.grouped, chat.incoming != true,
              let scope = chat.primary ? status : otherStatus[chat.id], scope.id == chat.device,
              !scope.removed, scope.devices.contains(where: { $0.id == scope.id && $0.active }) else { return nil }
        return scope
    }

    func members(_ chat: Chat) -> [Peer] {
        guard let scope = membership(chat) else { return [] }
        return scope.devices.filter(\.active).map { member in
            // Only a verified primary mapping may lead to a device detail page.
            if member.id == scope.id, let local { return local }
            if let mapped = member.primaryId, let peer = paired.first(where: { $0.id == mapped }) { return peer }
            return member
        }
    }

    var canAddDevices: Bool { !status.removed && local?.active == true }

    func canManage(_ chat: Chat) -> Bool {
        !chat.isDissolved && canAddDevices && membership(chat) != nil
    }

    func canAdd(to chat: Chat, removed: Bool) -> Bool {
        if chat.primary && !chat.grouped { return canAddDevices && chat.incoming != true }
        return !removed && canManage(chat)
    }

    func rooms(for id: String) -> [Chat] {
        chats.filter { chat in
            if chat.primary && !chat.grouped { return canAddDevices && chat.incoming != true && id == status.id }
            return !chat.isDissolved && members(chat).contains { $0.id == id }
        }
    }

    func invitationChoices(for target: String?) -> [Chat] {
        chats.filter { chat in
            guard !chat.primary && canManage(chat) else { return false }
            guard let target else { return true }
            return eligible(for: chat).contains { $0.id == target }
        }
    }

    func visibleChat(_ chat: Chat) -> Bool {
        if chat.incoming == true { return false }
        return !chat.grouped || membership(chat) != nil
    }

    var paired: [Peer] { status.devices.filter { $0.id != status.id && $0.active } }
    var local: Peer? { status.devices.first { $0.id == status.id } }

    func usingLocalModel(_ name: String) -> ChatDirectory {
        guard !primary.grouped, let index = status.devices.firstIndex(where: { $0.id == status.id }) else { return self }
        var result = self
        let peer = status.devices[index]
        let title = peer.name == peer.original ? name : peer.name
        result.status.devices[index] = Peer(id: peer.id, name: title, originalName: name, online: peer.online,
                                            current: peer.current, removed: peer.removed)
        return result
    }

    func chat(_ id: String) -> Chat? { chats.first { $0.id == id } }
    func roomNames(_ id: String) -> String {
        rooms(for: id).map(\.title).joined(separator: " · ")
    }
    func eligible(for chat: Chat?) -> [Peer] {
        guard canAddDevices else { return [] }
        guard let chat else { return paired }
        guard !chat.primary, canManage(chat) else { return [] }
        let excluded = Set(members(chat).map(\.id)).union(chat.members ?? []).union(chat.pendingDevices ?? [])
        return paired.filter { !excluded.contains($0.id) }
    }

    init(chats: [Chat], status: DeviceStatus) throws {
        guard let primary = chats.first(where: \.primary), primary.device == status.id,
              chats.filter(\.primary).count == 1, Set(chats.map(\.id)).count == chats.count else {
            throw DeviceStore.Failure.storage
        }
        self.primary = primary
        self.chats = [primary] + chats.filter { !$0.primary }.sorted {
            ($0.lastMessage?.timeMs ?? 0) > ($1.lastMessage?.timeMs ?? 0)
        }
        self.status = status
    }
}

struct Message: Decodable, Identifiable, Hashable, Sendable {
    let id: String
    let timeMs: Int64
    let author: String
    let text: String?
    let file: String?

    var date: Date { Date(timeIntervalSince1970: Double(timeMs) / 1000) }
    var summary: String { file.map(safeName) ?? text ?? "" }
}

struct FileState: Decodable, Identifiable, Equatable, Sendable {
    struct List: Decodable { let files: [FileState] }
    let id: String
    let size: Int64?
    let complete: Bool
    let state: String
    var formatted: String {
        guard let size else { return "" }
        return ByteCountFormatter.string(fromByteCount: size, countStyle: .file)
    }
}

func safeName(_ value: String) -> String {
    let last = value.split(omittingEmptySubsequences: false) { $0 == "/" || $0 == "\\" }.last ?? ""
    let filtered = last.unicodeScalars.filter { ![.control, .format].contains($0.properties.generalCategory) }
    let name = String(String.UnicodeScalarView(filtered)).trimmingCharacters(in: .whitespacesAndNewlines)
    return ["", ".", ".."].contains(name) || name.utf8.count > 240 ? String(localized: "Attachment") : name
}

struct Page: Decodable, Equatable, Sendable {
    let messages: [Message]
    let more: Bool
}

extension HistoryFilter {
    func path(chat: Chat, before: String? = nil, limit: Int = 40, calendar: Calendar = .current) -> String {
        var query = [URLQueryItem(name: "limit", value: String(limit))]
        if let before { query.append(URLQueryItem(name: "before", value: before)) }
        if let category { query.append(URLQueryItem(name: "kind", value: category.rawValue)) }
        if !term.isEmpty { query.append(URLQueryItem(name: "q", value: term)) }
        if let day, let interval = calendar.dateInterval(of: .day, for: day) {
            query.append(URLQueryItem(name: "from", value: String(Int64(interval.start.timeIntervalSince1970 * 1000))))
            query.append(URLQueryItem(name: "to", value: String(Int64(interval.end.timeIntervalSince1970 * 1000))))
        }
        var parts = URLComponents()
        parts.queryItems = query
        // Go decodes a raw plus as a space in a form query.
        let encoded = (parts.percentEncodedQuery ?? "").replacingOccurrences(of: "+", with: "%2B").replacingOccurrences(of: ";", with: "%3B")
        return "\(chat.path)/history?\(encoded)"
    }
}

struct ChatInput: Encodable, Sendable {
    var name: String?
    var icon: String?
    var devices: [String]?
    var device: String?
    var text: String?
    var preview: String?
    var replacement: String?
    var previous: String?
    var chats: [String]?
    var dismiss: Bool?
    var stop: Bool?
}

struct Receipt: Decodable, Sendable {
    let id: String?
}

extension JSONDecoder {
    static func mobile() -> JSONDecoder {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        return decoder
    }
}
