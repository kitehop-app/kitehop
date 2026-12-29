import UIKit
import UniformTypeIdentifiers

struct ClipboardValue: Equatable, Sendable {
    let kind: String
    let bytes: Data
    static let unsupported = ClipboardValue(kind: "", bytes: Data())

    init(kind: String, bytes: Data) {
        self.kind = kind
        self.bytes = bytes
    }

    init?(packet: Data) {
        guard packet.count > 1 else { return nil }
        switch packet.first {
        case 1: kind = "text"
        case 2: kind = "png"
        default: return nil
        }
        bytes = Data(packet.dropFirst())
    }
}

@MainActor
protocol RelayBoard {
    var active: Bool { get }
    var version: Int { get }
    func read() async -> ClipboardValue
    func write(_ value: ClipboardValue)
}

@MainActor
struct SystemBoard: RelayBoard {
    var active: Bool { UIApplication.shared.applicationState == .active }
    var version: Int { UIPasteboard.general.changeCount }

    func read() async -> ClipboardValue {
        let board = UIPasteboard.general
        if board.hasImages {
            guard let image = board.image else { return .unsupported }
            let width = image.size.width * image.scale
            let height = image.size.height * image.scale
            guard width <= 8192, height <= 8192, width * height <= CGFloat(16 << 20),
                  let png = await Task.detached(priority: .utility, operation: { image.pngData() }).value,
                  png.count <= 4 << 20 else { return .unsupported }
            return ClipboardValue(kind: "png", bytes: png)
        }
        if board.hasStrings, let text = board.string, !text.isEmpty, text.utf8.count <= 1 << 20 {
            return ClipboardValue(kind: "text", bytes: Data(text.utf8))
        }
        return .unsupported
    }

    func write(_ value: ClipboardValue) {
        let type = value.kind == "png" ? UTType.png : .utf8PlainText
        // Keep this write local to iOS. Only the paired connection carries it.
        UIPasteboard.general.setItems([[type.identifier: value.bytes]], options: [.localOnly: true])
    }
}

@MainActor
final class ClipboardRelay {
    private let sampler: ClipboardSampler
    private var activeID: String?
    private var loop: Task<Void, Never>?

    init(board: any RelayBoard) { sampler = ClipboardSampler(board: board) }
    deinit { loop?.cancel() }

    // Serialize transitions as well as samples. In particular, a slow read
    // from a retired session must not submit to its replacement.
    func update(id: String?, using store: any SampleStore, failed: @escaping @MainActor () -> Void) {
        guard id != activeID else { return }
        activeID = id
        let previous = loop
        previous?.cancel()
        loop = Task { [sampler] in
            await previous?.value
            guard !Task.isCancelled else { return }
            if previous != nil { _ = try? await store.exchange(.relay(false)) }
            guard id != nil, !Task.isCancelled else { return }
            do {
                _ = try await store.exchange(.relay(true))
                try Task.checkCancellation()
                // Sample only the generation on activation. Never read old contents.
                let board = sampler.board
                var version: Int?
                while !Task.isCancelled {
                    if board.active {
                        version = try await sampler.sample(version: version ?? board.version, using: store)
                    } else {
                        version = nil
                    }
                    try await Task.sleep(for: .milliseconds(80))
                }
            } catch {
                guard !Task.isCancelled else { return }
                _ = try? await store.exchange(.relay(false))
                if !Task.isCancelled { failed() }
            }
        }
    }
}

// A permission sheet can interrupt a read or retire the foreground lease.
// Claim each change before asking UIKit for data. The counter survives
// restarts of the sampling loop; no clipboard data is kept here.
@MainActor
final class ClipboardSampler {
    let board: any RelayBoard
    private var attempted: Int?

    init(board: any RelayBoard) { self.board = board }

    func sample(version: Int, using store: any SampleStore) async throws -> Int {
        guard board.active else { return version }
        let current = board.version
        if current != version {
            if let attempted, current <= attempted { return current }
            attempted = current
            let value = await board.read()
            try Task.checkCancellation()
            guard board.active, current == board.version else { return version }
            _ = try await store.exchange(.copy(value))
            return current
        }
        let packet = try await store.exchange(.takeCopy)
        try Task.checkCancellation()
        guard let value = ClipboardValue(packet: packet), board.active, board.version == current else {
            return version
        }
        board.write(value)
        return board.version
    }
}
