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

    static func previewLimit(width: Int, height: Int) -> Int {
        guard width > 0, height > 0 else { return 4000 }
        let long = max(width, height), short = min(width, height)
        let ratio = Double(short) / Double(long)
        var edge = min(long, 16_384, Int((16_000_000 / ratio).squareRoot()))
        while edge * Int((Double(edge) * ratio).rounded(.up)) > 16_000_000 { edge -= 1 }
        return edge
    }

    func thumbnail(maxPixel: Int? = 560) -> UIImage? {
        guard let source = CGImageSourceCreateWithURL(url as CFURL, nil),
              let identifier = CGImageSourceGetType(source) as String?, let type = UTType(identifier),
              type.conforms(to: .image), !type.conforms(to: .svg) else { return nil }
        let limit = maxPixel ?? {
            let metadata = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any]
            return Self.previewLimit(width: metadata?[kCGImagePropertyPixelWidth] as? Int ?? 0,
                                     height: metadata?[kCGImagePropertyPixelHeight] as? Int ?? 0)
        }()
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceThumbnailMaxPixelSize: limit,
            kCGImageSourceCreateThumbnailWithTransform: true, kCGImageSourceShouldCacheImmediately: true
        ]
        guard let image = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary) else { return nil }
        if maxPixel == nil {
            guard max(image.width, image.height) <= 16_384, image.width * image.height <= 16_000_000 else { return nil }
        }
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
    var standalone = false

    private var canLoadThumbnail: Bool {
        item.reservesPhotoTile && item.file?.complete == true && item.file?.size != nil
    }

    var body: some View {
        Group {
            if let image {
                if standalone {
                    Color.clear.frame(width: TileShape.width(image.size), height: TileShape.height)
                        .overlay { Image(uiImage: image).resizable().scaledToFill() }
                        .clipShape(TileShape.mask)
                        .overlay(TileShape.mask.strokeBorder(Color.primary.opacity(0.11)))
                        .contentShape(TileShape.mask)
                } else {
                    Image(uiImage: image).resizable().scaledToFill()
                }
            } else if standalone {
                VStack(spacing: 5) {
                    Image(systemName: item.file?.complete == true ? "photo" : item.chat.isDissolved ? "lock" : "arrow.down.circle")
                    Text(verbatim: safeName(item.message.summary)).lineLimit(2).font(.caption)
                    if let size = item.file?.formatted, !size.isEmpty {
                        Text(verbatim: size).font(.caption2).foregroundStyle(Color.muted)
                    }
                }.padding(8).frame(width: 128, height: TileShape.height)
                    .background(Color.field, in: TileShape.mask).clipShape(TileShape.mask)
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
    var preview: URL? { exported?.url }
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
        exported = nil
    }
}

extension View {
    func messageReader(selection: Binding<HistoryItem?>) -> some View {
        func selected(file: Bool) -> Binding<HistoryItem?> {
            Binding {
                guard let item = selection.wrappedValue, (item.message.file != nil) == file else { return nil }
                return item
            } set: { value in
                if let current = selection.wrappedValue, (current.message.file != nil) == file {
                    selection.wrappedValue = value
                }
            }
        }
        return sheet(item: selected(file: false)) { MessageReader(item: $0) }
            .fullScreenCover(item: selected(file: true)) { MessageReader(item: $0) }
    }
}

// A cached directory keeps the underlying navigation alive during an app lock.
// Only the live directory in the current read session authorizes a preview.
struct ReaderAccess: Equatable {
    var session: Int
    let owner: String
    let itemID: String
    let members: Set<String>

    init?(item: HistoryItem, directory: ChatDirectory?, foreground: Bool, phase: ScenePhase, session: Int) {
        guard foreground, phase == .active else { return nil }
        self.init(item: item, directory: directory, session: session)
    }

    init?(item: HistoryItem, directory: ChatDirectory?, session: Int) {
        guard let directory, let current = directory.chat(item.chat.id),
              current.device == item.chat.device, current.isDissolved == item.chat.isDissolved,
              let membership = directory.membership(current) else { return nil }
        self.session = session
        owner = directory.status.id
        itemID = item.id
        members = Set(membership.devices.filter(\.active).map(\.id))
    }
}

struct ReaderShareScope: Equatable {
    let access: ReaderAccess?
    let phase: ScenePhase
    let foreground: Bool
    let historySession: Int

    func permitsContinuation(from previous: Self) -> Bool {
        guard phase != .background, phase == .inactive || foreground, let access,
              historySession == previous.historySession, var prior = previous.access else { return false }
        // A system prompt pauses reads. Keep the activity only in the same
        // open store and with the same identity and audience.
        if phase == .inactive && !foreground && previous.foreground { prior.session = access.session }
        return prior == access
    }
}

struct MessageReader: View {
    private struct Refresh: Equatable {
        let access: ReaderAccess?
        let revision: UInt64?
        let retry: Int
    }
    @EnvironmentObject private var model: SampleModel
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var phase
    @Environment(\.accessibilityVoiceOverEnabled) private var voiceOver
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @StateObject private var session = AttachmentSession()
    @State private var checked: ReaderAccess?
    @State private var currentFile: FileState?
    @State private var failed = false
    @State private var retry = 0
    @State private var showingDetails = false
    @State private var sharing: Attachment?
    @State private var tools = true
    let item: HistoryItem

    private var access: ReaderAccess? {
        ReaderAccess(item: item, directory: model.directory, foreground: model.foreground,
                     phase: phase, session: model.readSession)
    }

    private var original: Attachment? {
        guard let access, checked == access, currentFile?.complete == true else { return nil }
        return session.exported
    }

    private var shareScope: ReaderShareScope {
        let identity = ReaderAccess(item: item, directory: model.directory, session: model.readSession)
        return ReaderShareScope(access: identity, phase: phase, foreground: model.foreground,
                                historySession: model.historySession)
    }

    var body: some View {
        let request = Refresh(access: access, revision: model.directory?.chat(item.chat.id)?.revision, retry: retry)
        ZStack {
            if item.isPhoto, access != nil, !failed, currentFile?.complete != false {
                photo(original)
            } else {
                NavigationStack {
                    contents
                        .navigationTitle(item.message.file == nil ? String(localized: "Message") :
                            (access == nil ? "" : item.message.summary))
                        .navigationBarTitleDisplayMode(.inline)
                        .toolbar {
                            if item.message.file == nil {
                                ToolbarItem(placement: .navigationBarTrailing) {
                                    SheetButton("Done", icon: "checkmark") { dismiss() }
                                }
                            } else {
                                ToolbarItem(placement: .navigationBarLeading) { closeButton }
                                if let file = original {
                                    ToolbarItemGroup(placement: .navigationBarTrailing) { actions(file) }
                                }
                            }
                        }
                }
            }
        }
        .operationAlert(model)
        .accessibilityAction(.escape) { dismiss() }
        .sheet(isPresented: $showingDetails) {
            NavigationStack {
                Group { if original != nil { details } }
                    .navigationTitle("Message Details")
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItem(placement: .navigationBarTrailing) {
                            SheetButton("Done", icon: "checkmark") { showingDetails = false }
                        }
                    }
            }
            .presentationDetents([.medium, .large])
        }
        .task(id: request) { await refresh(request) }
        .sheet(item: $sharing) { OriginalShare(file: $0) }
        .onChange(of: shareScope) { previous, current in
            guard let id = sharing?.id else { return }
            if previous.phase == .inactive && current.phase == .active && !current.foreground,
               previous.access == current.access, previous.historySession == current.historySession {
                // The parent observes the active phase in the same SwiftUI pass.
                Task { @MainActor in
                    if sharing?.id == id && !shareScope.permitsContinuation(from: previous) { sharing = nil }
                }
            } else if !current.permitsContinuation(from: previous) {
                sharing = nil
            }
        }
        .onDisappear { session.clear() }
    }

    @ViewBuilder private var contents: some View {
        if access == nil {
            if phase == .active && model.foreground && model.directory != nil {
                ContentUnavailableView("This message is no longer available.", systemImage: "lock")
            } else {
                Color.canvas.ignoresSafeArea()
            }
        } else if item.message.file == nil {
            details
        } else if let file = original {
            DocumentPreview(file: file, share: { sharing = file }).id(file.id)
        } else if failed {
            ContentUnavailableView {
                Label("Could not open this attachment.", systemImage: "doc")
            } actions: {
                Button("Try again") { retry += 1 }.buttonStyle(SecondaryButtonStyle())
            }
        } else if checked == access && currentFile?.complete == false {
            details
        } else {
            ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity).background(Color.canvas)
        }
    }

    private var closeButton: some View {
        Button { dismiss() } label: {
            Label("Close", systemImage: "xmark").labelStyle(.iconOnly).frame(minWidth: 44, minHeight: 44)
                .contentShape(Circle())
        }.accessibilityIdentifier("reader.close").keyboardShortcut(.cancelAction)
    }

    @ViewBuilder private func actions(_ file: Attachment) -> some View {
        Button { showingDetails = true } label: {
            Label("Message Details", systemImage: "info.circle").labelStyle(.iconOnly)
                .frame(minWidth: 44, minHeight: 44).contentShape(Circle())
        }.accessibilityIdentifier("reader.details")
        MessageCopyButton(item: item, file: file).accessibilityIdentifier("reader.copy")
        Button { sharing = file } label: {
            Label("Save or Share", systemImage: "square.and.arrow.up").labelStyle(.iconOnly)
                .frame(minWidth: 44, minHeight: 44).contentShape(Circle())
        }.accessibilityIdentifier("reader.share")
    }

    private func photo(_ file: Attachment?) -> some View {
        ZStack(alignment: .top) {
            Color.black.ignoresSafeArea()
            if let file {
                DocumentPreview(file: file, toggleTools: {
                    withAnimation(reduceMotion ? nil : .easeInOut(duration: 0.17)) { tools.toggle() }
                }, close: { dismiss() }, share: { sharing = file })
                .id(file.id).ignoresSafeArea()
            } else {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            if tools || voiceOver {
                HStack {
                    closeButton.modifier(PhotoGlass())
                    Spacer(minLength: 8)
                    if let file {
                        HStack(spacing: 3) { actions(file) }
                            .padding(.horizontal, 4).modifier(PhotoGlass())
                    }
                }
                .font(.system(size: 19, weight: .medium)).buttonStyle(.plain)
                .padding(.horizontal, 16).padding(.top, 8).transition(.opacity)
            }
        }
        .preferredColorScheme(.dark)
        .statusBarHidden(!tools && !voiceOver)
        .persistentSystemOverlays(tools || voiceOver ? .automatic : .hidden)
    }

    private func refresh(_ request: Refresh) async {
        guard !Task.isCancelled else { return }
        if request.access == nil || checked != request.access {
            clearPreview()
        }
        guard item.message.file != nil, let expected = request.access else { return }
        failed = false
        do {
            while !Task.isCancelled {
                let list = try await attachmentRead {
                    try await model.read(FileState.List.self, at: item.chat.path + "/files")
                }
                guard !Task.isCancelled, access == expected else { return }
                guard let state = list.files.first(where: { $0.id == item.message.id }) else {
                    throw DeviceStore.Failure.staleMessage
                }
                checked = expected
                currentFile = state
                if state.complete { break }
                sharing = nil
                showingDetails = false
                session.clear()
                guard !item.chat.isDissolved, state.state == "downloading" || state.state == "waiting" else { return }
                // Progress needn't change the revision of the message list.
                try await Task.sleep(for: .seconds(1))
            }
            guard !Task.isCancelled, session.exported == nil, !session.exporting else { return }
            session.open({ [item, model] in try await Attachment.export(item, using: model) }) {
                failed = true
            }
        } catch {
            guard !Task.isCancelled, access == expected else { return }
            if case DeviceStore.Failure.staleMessage = error {
                sharing = nil
            } else if original != nil {
                return
            }
            clearPreview()
            failed = true
        }
    }

    private func clearPreview() {
        showingDetails = false
        tools = true
        checked = nil
        currentFile = nil
        session.clear()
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
                    Text(verbatim: currentFile?.formatted ?? "").font(.footnote).foregroundStyle(Color.muted)
                }.padding(.vertical)
                if currentFile?.complete == false {
                    if item.chat.isDissolved {
                        Label("This file wasn’t saved on this device before the chat was dissolved.", systemImage: "lock")
                            .font(.subheadline).foregroundStyle(Color.muted)
                    } else if currentFile?.state == "downloading" {
                        ProgressView("Downloading…")
                    } else {
                        Button("Download") {
                            guard let directory = model.directory, let chat = directory.chat(item.chat.id),
                                  chat.device == item.chat.device, directory.canManage(chat) else { return }
                            let path = item.chat.path + "/files/" + item.message.id + "/fetch"
                            model.submit(.api(path, ChatInput(device: item.chat.device)), returning: Receipt.self) { _ in
                                retry += 1
                            }
                        }.buttonStyle(PrimaryButtonStyle()).disabled(model.busy)
                    }
                }
            }
            if let text = item.message.text, !text.isEmpty {
                MessageText(text: text)
            }
            MessageCopyButton(item: item, complete: currentFile?.complete)
        }
    }
}

// Keep the original alive until the system activity finishes, even if a
// permission prompt suspends the viewer and releases its own reference.
private struct OriginalShare: UIViewControllerRepresentable {
    let file: Attachment
    func makeCoordinator() -> Attachment { file }
    func makeUIViewController(context: Context) -> UIActivityViewController {
        UIActivityViewController(activityItems: [context.coordinator.url], applicationActivities: nil)
    }
    func updateUIViewController(_ controller: UIActivityViewController, context: Context) {}
}

private struct PhotoGlass: ViewModifier {
    @Environment(\.accessibilityReduceTransparency) private var opaque
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @ViewBuilder func body(content: Content) -> some View {
        if opaque {
            content.background(Color.panel, in: Capsule())
        } else if #available(iOS 26, *) {
            content.glassEffect(.regular.interactive(!reduceMotion), in: Capsule())
        } else {
            content.background(.regularMaterial, in: Capsule())
        }
    }
}
