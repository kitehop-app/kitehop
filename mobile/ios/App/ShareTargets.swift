import CryptoKit
import Intents
import UIKit

private func shareID(_ fields: [String]) -> String {
    Data(SHA256.hash(data: Data(fields.joined(separator: "\u{0}").utf8))).base64EncodedString()
}

struct ShareSnapshot: Equatable, Sendable {
    let owner: String
    let targets: [ShareTarget]
    let missing: Set<String>

    func published(previous: [ShareTarget]) -> [ShareTarget] {
        targets + previous.filter { $0.route.owner == owner && missing.contains($0.route.room) }
    }
}

extension ChatDirectory {
    var shareOwner: String { shareID([status.id]) }
    private func roomID(_ chat: Chat) -> String { shareID([status.id, chat.id, chat.device]) }

    func reviewChat(for route: ShareRoute) -> Chat? {
        guard route.owner == shareOwner else { return nil }
        return chats.first { roomID($0) == route.room && membership($0) != nil }
    }

    // Names, online state and the latest message are not identity. Bind
    // suggestions and pending sends to both local identities and the audience.
    func shareTarget(for chat: Chat) -> ShareTarget? {
        guard !chat.pending, canManage(chat), let scope = membership(chat),
              self.chat(chat.id)?.device == chat.device, self.chat(chat.id)?.isDissolved == false else { return nil }
        let members = scope.devices.filter(\.active).map(\.id).sorted()
        let components = [status.id, chat.id, chat.device] + members + ["pending"] + (chat.pendingDevices ?? []).sorted()
        let route = ShareRoute(owner: shareOwner, room: roomID(chat), audience: shareID(components))
        let symbol = chat.primary ? "macbook.and.iphone" : ChatIcon.symbols[chat.glyph] ?? "bubble.left"
        return ShareTarget(route: route, title: chat.title, symbol: symbol, count: members.count)
    }

    var shareTargets: [ShareTarget] { chats.compactMap(shareTarget) }

    // loadMemberships can omit a scope for one poll while its store is
    // changing. A missing snapshot is not proof a pending share was revoked.
    var shareSnapshot: ShareSnapshot {
        let missing = chats.filter {
            canAddDevices && !$0.primary && !$0.isDissolved && $0.grouped && !$0.pending &&
                $0.incoming != true && otherStatus[$0.id] == nil
        }
        return ShareSnapshot(owner: shareOwner, targets: shareTargets, missing: Set(missing.map(roomID)))
    }

    func destination(for token: String) -> Chat? {
        chats.first { shareTarget(for: $0)?.id == token }
    }
}

@MainActor
enum ShareSuggestions {
    static func interaction(for target: ShareTarget) -> INInteraction {
        let intent = INSendMessageIntent(recipients: nil, outgoingMessageType: .outgoingMessageText, content: nil,
                                         speakableGroupName: INSpeakableString(spokenPhrase: target.title),
                                         conversationIdentifier: target.id, serviceName: nil, sender: nil, attachments: nil)
        let avatar = UIGraphicsImageRenderer(size: CGSize(width: 180, height: 180)).pngData { context in
            UIColor(white: 0.16, alpha: 1).setFill()
            context.fill(CGRect(x: 0, y: 0, width: 180, height: 180))
            let config = UIImage.SymbolConfiguration(pointSize: 71, weight: .medium)
            if let symbol = UIImage(systemName: target.symbol, withConfiguration: config) {
                symbol.withTintColor(.white, renderingMode: .alwaysOriginal)
                    .draw(at: CGPoint(x: 90 - symbol.size.width / 2, y: 90 - symbol.size.height / 2))
            }
        }
        intent.setImage(INImage(imageData: avatar), forParameterNamed: \.speakableGroupName)
        let interaction = INInteraction(intent: intent, response: nil)
        interaction.groupIdentifier = target.id
        interaction.direction = .outgoing
        return interaction
    }

    // Keep opaque IDs until the system confirms removal, including across
    // a restart during deletion. Do not persist names or message contents.
    private static let ledger = "shareSuggestionIDs"
    private static var registered: Set<String> {
        get { Set(UserDefaults.standard.stringArray(forKey: ledger) ?? []) }
        set { UserDefaults.standard.set(Array(newValue), forKey: ledger) }
    }
    private static var removing: [String: UUID] = [:]
    private static var donating: [String: Int] = [:]
    private static var protected = false

    static func protectChats(_ enabled: Bool) {
        protected = enabled
        if enabled { reconcile(with: []) }
    }

    static func sent(_ target: ShareTarget) {
        guard !protected else { return }
        removing[target.id] = nil
        registered.insert(target.id)
        donating[target.id, default: 0] += 1
        interaction(for: target).donate { _ in
            Task { @MainActor in
                donating[target.id, default: 0] -= 1
                if donating[target.id] == 0 { donating[target.id] = nil }
                if protected { reconcile(with: []) }
            }
        }
    }

    static func reconcile(with targets: [ShareTarget]) {
        let valid = protected ? [] : Set(targets.map(\.id))
        for id in registered.subtracting(valid).subtracting(removing.keys).subtracting(donating.keys) {
            let attempt = UUID()
            removing[id] = attempt
            INInteraction.delete(with: id) { error in
                Task { @MainActor in
                    guard removing[id] == attempt else { return }
                    if error == nil { registered.remove(id) }
                    removing[id] = nil
                }
            }
        }
    }
}
