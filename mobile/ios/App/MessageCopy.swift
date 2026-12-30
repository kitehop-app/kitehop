import SwiftUI
import UniformTypeIdentifiers
import ImageIO

enum MessageCopy: Equatable {
    case text(String), image, filename(String)

    init(_ item: HistoryItem, attachment: Bool = false) {
        if !attachment, let text = item.message.text, !text.isEmpty { self = .text(text) }
        else if item.isPhoto { self = .image }
        else { self = .filename(item.message.summary) }
    }

    var title: LocalizedStringKey {
        switch self {
        case .text: return "Copy"
        case .image: return "Copy Image"
        case .filename: return "Copy Filename"
        }
    }

    // Preserve the original photo. Never put a path, a thumbnail or a
    // potentially active document on the pasteboard as an image.
    static func imageData(_ file: Attachment) throws -> (Data, String) {
        let metadata = try file.url.resourceValues(forKeys: [.fileSizeKey])
        guard let count = metadata.fileSize, count > 0, count <= 32 * 1024 * 1024,
              let source = CGImageSourceCreateWithURL(file.url as CFURL, nil),
              let identifier = CGImageSourceGetType(source) as String?, let type = UTType(identifier),
              type.conforms(to: .image), !type.conforms(to: .svg), CGImageSourceGetCount(source) > 0,
              CGImageSourceGetStatus(source) == .statusComplete else { throw DeviceStore.Failure.operation }
        return (try Data(contentsOf: file.url), identifier)
    }
}

// A newer tap wins even if an older export completes first. A change
// outside the app also invalidates the request without reading board data.
@MainActor
final class ImageCopyOrder {
    static let shared = ImageCopyOrder()
    struct Request: Equatable {
        let id = UUID()
        let message: String
        let changeCount: Int
    }
    private var latest: UUID?

    func begin(message: String, changeCount: Int) -> Request {
        let request = Request(message: message, changeCount: changeCount)
        latest = request.id
        return request
    }

    func current(_ request: Request, message: String, changeCount: Int) -> Bool {
        latest == request.id && request.message == message && request.changeCount == changeCount
    }

    func cancel(_ request: Request) {
        if latest == request.id { latest = nil }
    }
}

struct MessageCopyButton: View {
    let item: HistoryItem
    var file: Attachment?
    var complete: Bool?

    var body: some View {
        CopyControl(item: item, file: file, complete: complete, attachment: file != nil) { label, copying, enabled, copy in
            Button(action: copy) {
                Group {
                    if copying { ProgressView().controlSize(.mini) }
                    else {
                        Image(systemName: label.copied ? "checkmark" : "doc.on.doc")
                            .font((file == nil ? Font.caption : .body).weight(.medium))
                            .foregroundStyle(enabled ? Color.controlInk : .muted)
                    }
                }
                .frame(minWidth: 44, minHeight: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain).disabled(!enabled || copying)
            .accessibilityLabel(label.title)
            .accessibilityHint(enabled ? Text("") : Text("Download to copy this image."))
        }
    }
}

struct AttachmentCopyMenu: ViewModifier {
    let item: HistoryItem

    func body(content: Content) -> some View {
        // The request must outlive the transient menu, but never the row.
        CopyControl(item: item, attachment: true) { label, copying, enabled, copy in
            content.contextMenu {
                Button(action: copy) {
                    Label(label.title, systemImage: label.copied ? "checkmark" : "doc.on.doc")
                }.disabled(!enabled || copying)
            }
            .accessibilityHint(enabled ? Text("") : Text("Download to copy this image."))
            .accessibilityActions {
                if enabled && !copying { Button(label.title, action: copy) }
            }
        }
    }
}

private struct CopyControl<Content: View>: View {
    @EnvironmentObject private var model: SampleModel
    @Environment(\.scenePhase) private var phase
    let item: HistoryItem
    var file: Attachment?
    var complete: Bool?
    let attachment: Bool
    let content: ((title: LocalizedStringKey, copied: Bool), Bool, Bool, @escaping () -> Void) -> Content
    @State private var request: ImageCopyOrder.Request?
    private var copying: Bool { request != nil }
    @State private var copied = false
    private var action: MessageCopy { MessageCopy(item, attachment: attachment) }
    private var label: LocalizedStringKey {
        if copying { return "Copying…" }
        return copied ? "Copied" : action.title
    }
    private var available: Bool {
        action != .image || file != nil || (complete ?? item.file?.complete) == true
    }

    var body: some View {
        content((label, copied), copying, available) {
            guard available, !copying, phase == .active else { return }
            switch action {
            case .text(let text), .filename(let text):
                UIPasteboard.general.string = text
                copied = true
            case .image:
                request = ImageCopyOrder.shared.begin(message: item.id, changeCount: UIPasteboard.general.changeCount)
            }
        }
        .onChange(of: phase) { if phase != .active { cancel() } }
        .onChange(of: item.id) { cancel() }
        .onDisappear { cancel() }
        .task(id: request) {
            guard let request, phase == .active else { return }
            defer {
                ImageCopyOrder.shared.cancel(request)
                if self.request == request { self.request = nil }
            }
            guard isCurrent(request) else { return }
            do {
                let photo: Attachment
                if let file { photo = file }
                else { photo = try await Attachment.export(item, using: model) }
                let (data, type) = try await Task.detached(priority: .userInitiated) {
                    try MessageCopy.imageData(photo)
                }.value
                try Task.checkCancellation()
                guard isCurrent(request) else { return }
                UIPasteboard.general.setData(data, forPasteboardType: type)
                copied = true
            } catch {
                if !Task.isCancelled, isCurrent(request) { model.actionError = "Couldn’t copy this image. Try Save or Share instead." }
            }
        }
        .task(id: copied) {
            guard copied else { return }
            do { try await Task.sleep(for: .seconds(1.4)); copied = false } catch {}
        }
    }

    private func isCurrent(_ active: ImageCopyOrder.Request) -> Bool {
        guard request == active, phase == .active, let book = model.directory, let chat = book.chat(item.chat.id),
              chat.device == item.chat.device, book.membership(chat) != nil else { return false }
        return ImageCopyOrder.shared.current(active, message: item.id, changeCount: UIPasteboard.general.changeCount)
    }

    private func cancel() {
        if let request { ImageCopyOrder.shared.cancel(request) }
        request = nil
        copied = false
    }
}
