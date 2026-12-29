import Foundation

struct SampleMessage: Decodable, Identifiable, Equatable, Sendable {
    let id: String
    let author: String
    let text: String

    func matches(_ other: SampleMessage) -> Bool {
        id == other.id && author == other.author && text.utf8.elementsEqual(other.text.utf8)
    }
}

struct Snapshot: Decodable, Equatable, Sendable {
    let id: String
    let port: Int
    let grouped: Bool
    let online: Int
    let pending: Bool
    let step: String
    let code: String
    let token: String
    let error: String
    let messages: [SampleMessage]
    var restore: Bool?
    var replacement: String?

    var pairing: Bool {
        ["searching", "connecting", "code", "confirm", "waiting_join", "digits", "matched"].contains(step)
    }

    // The bridge can truncate previews at 4096 UTF-8 bytes. A multibyte
    // character at that boundary can leave only 4093 bytes. Use short test
    // messages for an exact comparison after reopening the database.
    func canVerify(_ message: SampleMessage) -> Bool {
        message.author != id && message.text.utf8.count < 4093
            && messages.contains(where: { $0.matches(message) })
    }
}

struct ReopenCheck: Sendable {
    enum Result { case identityOnly, matched, changedIdentity, missingMessage }
    let previousID: String
    let previousPort: Int
    let messageID: String?
    let result: Result

    init(before: Snapshot, after: Snapshot, message: SampleMessage?) {
        previousID = before.id
        previousPort = before.port
        messageID = message?.id
        if before.id != after.id {
            result = .changedIdentity
        } else if let message {
            result = before.canVerify(message) && after.canVerify(message) ? .matched : .missingMessage
        } else {
            result = .identityOnly
        }
    }
}
