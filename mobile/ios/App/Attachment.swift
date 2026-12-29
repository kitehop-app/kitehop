import SwiftUI
import PhotosUI
import ImageIO
import UniformTypeIdentifiers

// A picker URL can expire when its callback returns. Only private, short-lived
// copies cross the Go boundary. Each export gets an empty directory of its own.
final class Attachment: Identifiable, Sendable, Transferable {
    let url: URL
    private let directory: URL

    init(name: String) throws {
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("KiteHop-" + UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false,
            attributes: [.posixPermissions: 0o700, .protectionKey: FileProtectionType.complete])
        url = directory.appendingPathComponent(safeName(name))
    }

    deinit { try? FileManager.default.removeItem(at: directory) }

    static func stage(_ original: URL) throws -> Attachment {
        let scope = original.startAccessingSecurityScopedResource()
        defer { if scope { original.stopAccessingSecurityScopedResource() } }
        let copy = try Attachment(name: original.lastPathComponent)
        var error: NSError?
        var failed = true
        NSFileCoordinator().coordinate(readingItemAt: original, options: [], error: &error) { source in
            do {
                let values = try source.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey])
                guard values.isRegularFile == true, values.isSymbolicLink != true else { return }
                try FileManager.default.copyItem(at: source, to: copy.url)
                try FileManager.default.setAttributes([.protectionKey: FileProtectionType.complete],
                                                      ofItemAtPath: copy.url.path)
                failed = false
            } catch { return }
        }
        guard error == nil, !failed else { throw DeviceStore.Failure.operation }
        return copy
    }

    static var transferRepresentation: some TransferRepresentation {
        FileRepresentation(importedContentType: .image) { try stage($0.file) }
        FileRepresentation(importedContentType: .movie) { try stage($0.file) }
    }

    @MainActor static func export(_ item: HistoryItem, using model: SampleModel) async throws -> Attachment {
        guard let book = model.directory, let chat = book.chat(item.chat.id), chat.device == item.chat.device,
              book.membership(chat) != nil else { throw DeviceStore.Failure.staleMessage }
        let file = try Attachment(name: item.message.summary)
        _ = try await model.data(.export(chat: item.chat.id, message: item.message.id, destination: file.url))
        return file
    }

    func thumbnail(maxPixel: Int = 560) -> UIImage? {
        guard let source = CGImageSourceCreateWithURL(url as CFURL, nil),
              let identifier = CGImageSourceGetType(source) as String?, let type = UTType(identifier),
              type.conforms(to: .image), !type.conforms(to: .svg) else { return nil }
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceThumbnailMaxPixelSize: maxPixel,
            kCGImageSourceCreateThumbnailWithTransform: true, kCGImageSourceShouldCacheImmediately: true
        ]
        guard let image = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary) else { return nil }
        return UIImage(cgImage: image)
    }
}

extension HistoryItem {
    var isPhoto: Bool {
        guard let name = message.file else { return false }
        return PreviewKind(name) == .image
    }

    // Reserve the same space before the download finishes. An unknown
    // length may reserve a tile, but cannot start a thumbnail decode.
    var reservesPhotoTile: Bool {
        isPhoto && (file?.size ?? 0) <= 8 * 1024 * 1024
    }
}

struct AttachmentIcon: View {
    let name: String

    var body: some View {
        let ext = (name as NSString).pathExtension.uppercased()
        Image(systemName: "doc.fill").font(.system(size: 39)).foregroundStyle(Color.controlInk)
            .overlay(alignment: .bottom) {
                Text(verbatim: String(ext.prefix(3))).font(.caption2.bold()).foregroundStyle(Color.onControl).padding(.bottom, 6)
            }.frame(width: 38, height: 44).accessibilityHidden(true)
    }
}

// A short-lived session change can interrupt a read even when SwiftUI
// keeps the same view alive. Never retry the user-initiated export itself.
@MainActor
func attachmentRead<T>(_ operation: () async throws -> T) async throws -> T {
    while true {
        try Task.checkCancellation()
        do {
            let result = try await operation()
            try Task.checkCancellation()
            return result
        } catch is CancellationError {
            try await Task.sleep(for: .milliseconds(120))
        }
    }
}

struct AttachmentImage: View {
    @EnvironmentObject private var model: SampleModel
    @Environment(\.scenePhase) private var phase
    @State private var image: UIImage?
    let item: HistoryItem

    private var canLoadThumbnail: Bool {
        item.reservesPhotoTile && item.file?.complete == true && item.file?.size != nil
    }

    var body: some View {
        Group {
            if let image {
                Image(uiImage: image).resizable().scaledToFill()
            } else {
                VStack {
                    AttachmentIcon(name: item.message.summary)
                    Text(verbatim: item.message.summary).font(.caption).lineLimit(1)
                }.padding(6)
            }
        }
        .task(id: phase == .active && model.directory != nil && canLoadThumbnail) {
            guard canLoadThumbnail else {
                image = nil
                return
            }
            guard phase == .active, model.directory != nil, image == nil else { return }
            guard let copy = try? await attachmentRead({ try await Attachment.export(item, using: model) }) else { return }
            let thumbnail = await Task.detached(priority: .utility) { copy.thumbnail() }.value
            if !Task.isCancelled { image = thumbnail }
        }
    }
}

@MainActor
final class AttachmentSession: ObservableObject {
    @Published private(set) var exported: Attachment?
    @Published var preview: URL?
    @Published private(set) var exporting = false
    private var task: Task<Void, Never>?

    deinit { task?.cancel() }

    @discardableResult
    func open(_ export: @escaping () async throws -> Attachment, failed: @escaping () -> Void) -> Task<Void, Never> {
        cancel()
        exporting = true
        let next = Task { [weak self] in
            defer { if !Task.isCancelled { self?.exporting = false } }
            do {
                let copy = try await export()
                try Task.checkCancellation()
                self?.exported = copy
                self?.preview = copy.url
            } catch is CancellationError {
                return
            } catch {
                if !Task.isCancelled { failed() }
            }
        }
        task = next
        return next
    }

    func cancel() {
        task?.cancel()
        task = nil
        exporting = false
    }

    func clear() {
        cancel()
        preview = nil
        exported = nil
    }
}

struct MessageReader: View {
    private struct Refresh: Equatable {
        let active: Bool
        let revision: UInt64?
    }
    @EnvironmentObject private var model: SampleModel
    @Environment(\.dismiss) private var dismiss
    @StateObject private var session = AttachmentSession()
    @Environment(\.scenePhase) private var phase
    @State private var currentFile: FileState?
    @State private var showingDetails = false
    private var fileState: FileState? { currentFile ?? item.file }
    let item: HistoryItem

    var body: some View {
        NavigationStack {
            Group {
                if !showingDetails, let file = session.exported, session.preview != nil {
                    DocumentPreview(file: file).id(file.id)
                        .safeAreaInset(edge: .bottom) {
                            HStack {
                                MessageCopyButton(item: item, file: file)
                                Spacer()
                                ShareLink(item: file.url) {
                                    Label("Save or Share", systemImage: "square.and.arrow.up")
                                }.buttonStyle(SecondaryButtonStyle())
                            }.padding(.horizontal, 18).padding(.vertical, 5).background(.bar)
                        }
                } else { details }
            }
            .navigationTitle(item.message.file.map(safeName) ?? String(localized: "Message"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                if session.exported != nil {
                    ToolbarItem(placement: .navigationBarLeading) {
                        SheetButton(showingDetails ? "Preview" : "Message Details", icon: showingDetails ? "eye" : "info.circle") {
                            showingDetails.toggle()
                        }
                    }
                }
                ToolbarItem(placement: .navigationBarTrailing) { SheetButton("Done", icon: "checkmark") { dismiss() } }
            }
        }.operationAlert(model)
        .task(id: Refresh(active: phase == .active, revision: model.directory?.chat(item.chat.id)?.revision)) {
            guard item.message.file != nil, phase == .active else { return }
            do {
                let list = try await attachmentRead {
                    try await model.read(FileState.List.self, at: item.chat.path + "/files")
                }
                try Task.checkCancellation()
                currentFile = list.files.first { $0.id == item.message.id }
                if currentFile?.complete == true, session.exported == nil, !session.exporting { open() }
            } catch {
                if !Task.isCancelled { currentFile = nil }
            }
        }
        .onDisappear { session.cancel() }
        .onChange(of: phase) { if $0 != .active { session.clear() } }
    }

    private func open() {
        guard let directory = model.directory, let current = directory.chat(item.chat.id),
              current.device == item.chat.device, directory.membership(current) != nil,
              fileState?.complete == true, phase == .active else { return }
        if session.exported != nil { showingDetails = false; return }
        session.open({ [item, model] in try await Attachment.export(item, using: model) }) { [model] in
            model.actionError = "Could not open this attachment."
        }
    }

    private var details: some View {
        PaddedPage {
            HStack {
                ChatIcon(icon: item.chat.glyph, size: 44)
                VStack(alignment: .leading) {
                    Text(verbatim: item.chat.title + " · " + item.author).font(.headline)
                    Text(item.message.date.formatted()).font(.footnote).foregroundStyle(Color.muted)
                }
            }
            if let file = item.message.file {
                HStack(spacing: 12) {
                    AttachmentIcon(name: file)
                    Text(verbatim: safeName(file)).font(.headline)
                    Spacer()
                    Text(verbatim: fileState?.formatted ?? "").font(.footnote).foregroundStyle(Color.muted)
                }.padding(.vertical)
                if fileState?.complete == true {
                    if session.exporting { ProgressView().frame(maxWidth: .infinity) }
                    else {
                        Button("Open attachment", action: open)
                            .buttonStyle(PrimaryButtonStyle()).disabled(phase != .active)
                    }
                } else if model.displayedDirectory?.chat(item.chat.id)?.isDissolved == true {
                    Label("This file wasn’t saved on this device before the chat was dissolved.", systemImage: "lock")
                        .font(.subheadline).foregroundStyle(Color.muted)
                } else if fileState?.state == "downloading" {
                    ProgressView("Downloading…")
                } else {
                    Button("Download") {
                        guard let directory = model.directory, let chat = directory.chat(item.chat.id),
                              chat.device == item.chat.device, directory.canManage(chat) else { return }
                        let path = item.chat.path + "/files/" + item.message.id + "/fetch"
                        model.submit(.api(path, ChatInput(device: item.chat.device)), returning: Receipt.self) { _ in }
                    }.buttonStyle(PrimaryButtonStyle()).disabled(model.busy)
                }
            }
            if let text = item.message.text, !text.isEmpty {
                MessageText(text: text)
            }
            MessageCopyButton(item: item, complete: fileState?.complete)
        }
    }
}
