import Foundation

// The native actor serializes each Go call, but independent Tasks can arrive
// out of order. Queue requests on the main actor before leaving the UI.
@MainActor
final class DeviceWork {
    private var tail: Task<Void, Never>?

    @discardableResult
    func enqueue(_ operation: @escaping @MainActor () async -> Void) -> Task<Void, Never> {
        let previous = tail
        let next = Task {
            await previous?.value
            await operation()
        }
        tail = next
        return next
    }
}

struct PeerCandidates {
    enum Failure: Error { case invalid }

    private var manual: String?
    private var applied: [String] = []

    mutating func opened() { applied = [] }

    // Explicit attempts always reach Go, even when the user tries the same
    // address again. A malformed discovery response must never block them.
    mutating func select(_ address: String, install: (String) throws -> Void) throws {
        guard !address.isEmpty, address.utf8.count <= 512,
              !address.contains(where: { $0.isWhitespace || $0.isNewline }) else { throw Failure.invalid }
        try install(address)
        manual = address
        applied = [address]
    }

    mutating func refresh(_ nearby: [String], install: (String) throws -> Void) throws {
        let selected = manual.map { [$0] } ?? []
        let list = Array((selected + nearby.filter { $0 != manual }).prefix(512))
        guard list != applied else { return }
        do {
            try install(list.joined(separator: "\n"))
            applied = list
        } catch {
            // Go validates a whole replacement before changing its targets.
            // Keep only previously accepted peers still on the current link,
            // plus the explicit address. Never retry the same rejected list.
            let previous = Set(applied)
            let fallback = list.filter { $0 == manual || previous.contains($0) }
            if fallback != applied && fallback != list {
                try install(fallback.joined(separator: "\n"))
                applied = fallback
            }
            throw error
        }
    }
}
