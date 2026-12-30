import SwiftUI
import PDFKit
import QuickLook
import UniformTypeIdentifiers

enum PreviewKind: Equatable {
    case image, pdf, markdown, text, system

    init(_ name: String) {
        let ext = (name as NSString).pathExtension.lowercased()
        let type = UTType(filenameExtension: ext)
        // Never hand active web documents or shortcuts to a browser or a
        // system preview generator. Show their source, or just offer export.
        if ["md", "markdown", "mdown", "mkd"].contains(ext) { self = .markdown }
        else if ext == "pdf" { self = .pdf }
        else if ["svg", "svgz", "html", "htm", "xhtml", "mhtml", "mht", "webarchive",
                 "webloc", "url", "xml", "json", "yaml", "yml", "toml", "log", "tex",
                 "eml", "inetloc", "mailloc", "ftploc", "fileloc", "shtml", "emlx",
                 "ini", "csv", "tsv", "js", "ts", "tsx", "go", "sql", "sh"].contains(ext)
                    || type?.conforms(to: .text) == true
                    || ["com.apple.internet-location", "com.apple.mail.email"].contains(where: {
                        guard let base = UTType($0) else { return false }
                        return type?.conforms(to: base) == true
                    }) { self = .text }
        else if type?.conforms(to: .image) == true { self = .image }
        else { self = .system }
    }

    // Only local document and media formats go to the embedded viewer.
    // Unknown extensions, playlists and shortcuts remain export-only.
    static func allowsQuickLook(_ name: String) -> Bool {
        let ext = (name as NSString).pathExtension.lowercased()
        return ["doc", "docx", "xls", "xlsx", "ppt", "pptx", "pages", "numbers", "key",
                "odt", "ods", "odp", "mov", "mp4", "m4v", "mp3", "m4a", "wav", "aiff", "aac"].contains(ext)
    }

    static func readText(_ url: URL) throws -> String {
        let stream = try FileHandle(forReadingFrom: url)
        defer { try? stream.close() }
        let limit = 2 * 1024 * 1024
        let data = try stream.read(upToCount: limit + 1) ?? Data()
        guard data.count <= limit else { throw DeviceStore.Failure.operation }
        let utf16 = data.starts(with: [0xff, 0xfe]) || data.starts(with: [0xfe, 0xff])
        guard var text = String(data: data, encoding: utf16 ? .utf16 : .utf8),
              !text.utf8.contains(0) else { throw DeviceStore.Failure.operation }
        if text.first == "\u{feff}" { text.removeFirst() }
        return text
    }
}

struct DocumentPreview: View {
    let file: Attachment
    var toggleTools: () -> Void = {}
    var close: () -> Void = {}
    var share: (() -> Void)?
    private enum Content {
        case loading, image(UIImage), pdf(PDFDocument), text(String, Bool), quickLook, unavailable
    }
    @State private var content = Content.loading
    @State private var sourceMode = false

    var body: some View {
        Group {
            switch content {
            case .loading:
                ProgressView()
            case .image(let image):
                ZoomPreview(image: image, name: file.url.lastPathComponent, toggleTools: toggleTools, close: close)
            case .pdf(let document):
                PDFReader(document: document)
            case .text(let text, let markdown):
                let canSwitch = markdown || file.url.pathExtension.lowercased() == "txt"
                let source = sourceMode || !canSwitch
                VStack(spacing: 0) {
                    if canSwitch {
                        Picker("Display", selection: $sourceMode) {
                            Text("Preview").tag(false)
                            Text("Source").tag(true)
                        }
                        .pickerStyle(.segmented).frame(maxWidth: 320).padding(.horizontal, 20).padding(.top, 8)
                        .accessibilityIdentifier("reader.source")
                    }
                    MessageText(text: text, document: true, markdown: markdown && !source, monospaced: source)
                        .frame(maxWidth: .infinity)
                        .accessibilityIdentifier("reader.text")
                }
            case .quickLook:
                LocalDocument(file: file).accessibilityIdentifier("reader.quickLook")
            case .unavailable:
                ContentUnavailableView {
                    Label("Preview unavailable", systemImage: "doc")
                } description: {
                    Text("Save or share this file to open it in another app.")
                } actions: {
                    if let share {
                        Button(action: share) { Label("Save or Share", systemImage: "square.and.arrow.up") }
                            .buttonStyle(SecondaryButtonStyle())
                    }
                }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(PreviewKind(file.url.lastPathComponent) == .image ? Color.black : Color.canvas)
        .task(id: file.id) {
            let name = file.url.lastPathComponent
            let kind = PreviewKind(name)
            switch kind {
            case .image:
                let image = await Task.detached(priority: .userInitiated) {
                    file.thumbnail(maxPixel: nil)
                }.value
                guard !Task.isCancelled else { return }
                content = image.map(Content.image) ?? .unavailable
            case .pdf:
                let pdf = await Task.detached(priority: .userInitiated) { () -> PDFDocument? in
                    guard let size = try? file.url.resourceValues(forKeys: [.fileSizeKey]).fileSize,
                          size <= 128 * 1024 * 1024, let pdf = PDFDocument(url: file.url),
                          !pdf.isLocked, pdf.pageCount > 0 else { return nil }
                    return pdf
                }.value
                guard !Task.isCancelled else { return }
                content = pdf.map(Content.pdf) ?? .unavailable
            case .text, .markdown:
                let text = await Task.detached(priority: .userInitiated) {
                    try? PreviewKind.readText(file.url)
                }.value
                guard !Task.isCancelled else { return }
                content = text.map { .text($0, kind == .markdown && $0.utf8.count <= MessageRenderer.richLimit) } ?? .unavailable
            case .system:
                content = PreviewKind.allowsQuickLook(name) && QLPreviewController.canPreview(file.url as NSURL)
                    ? .quickLook : .unavailable
            }
        }
    }
}

private struct LocalDocument: UIViewControllerRepresentable {
    let file: Attachment

    func makeCoordinator() -> Coordinator { Coordinator(file: file) }
    func makeUIViewController(context: Context) -> QLPreviewController {
        let controller = QLPreviewController()
        controller.delegate = context.coordinator
        controller.dataSource = context.coordinator
        return controller
    }

    func updateUIViewController(_ controller: QLPreviewController, context: Context) {}

    static func dismantleUIViewController(_ controller: QLPreviewController, coordinator: Coordinator) {
        controller.dataSource = nil
        controller.delegate = nil
    }

    final class Coordinator: NSObject, QLPreviewControllerDataSource, QLPreviewControllerDelegate {
        let file: Attachment
        init(file: Attachment) { self.file = file }

        func numberOfPreviewItems(in controller: QLPreviewController) -> Int { 1 }
        func previewController(_ controller: QLPreviewController, previewItemAt index: Int) -> QLPreviewItem {
            file.url as NSURL
        }
        func previewController(_ controller: QLPreviewController, shouldOpen url: URL, for item: QLPreviewItem) -> Bool {
            false
        }
        func previewController(_ controller: QLPreviewController, editingModeFor item: QLPreviewItem) -> QLPreviewItemEditingMode {
            .disabled
        }
    }
}

struct PageJump: Equatable {
    let page: Int
    let id = UUID()

    init?(_ value: String, count: Int) {
        guard let page = Int(value.trimmingCharacters(in: .whitespacesAndNewlines)),
              page > 0, page <= count else { return nil }
        self.page = page
    }
}

private struct PDFReader: View {
    let document: PDFDocument
    @State private var page = 1
    @State private var enteringPage = false
    @State private var number = ""
    @State private var jump: PageJump?
    @FocusState private var editing: Bool

    var body: some View {
        PDFPreview(document: document, page: $page, jump: jump)
            .accessibilityIdentifier("reader.pdf")
            .overlay(alignment: .bottomTrailing) {
                Button {
                    number = ""
                    enteringPage = true
                } label: {
                    HStack(spacing: 7) {
                        Image(systemName: "book.pages")
                        Text(verbatim: "\(page) / \(document.pageCount)").monospacedDigit()
                    }.font(.subheadline.weight(.medium))
                        .padding(.horizontal, 16).frame(minHeight: 44)
                        .background(.regularMaterial, in: Capsule())
                }
                .buttonStyle(.plain).disabled(document.pageCount < 2).padding(14)
                .accessibilityLabel("Page \(page) of \(document.pageCount)")
                .accessibilityHint("Go to page").accessibilityIdentifier("reader.page")
                .popover(isPresented: $enteringPage) {
                    VStack(alignment: .leading, spacing: 12) {
                        Text("Go to page").font(.headline)
                        TextField("Page number", text: $number)
                            .keyboardType(.numberPad).textFieldStyle(.roundedBorder)
                            .focused($editing).onSubmit(go).accessibilityIdentifier("reader.pageNumber")
                            .toolbar {
                                ToolbarItem(placement: .keyboard) {
                                    Button("Go", action: go)
                                        .disabled(PageJump(number, count: document.pageCount) == nil)
                                }
                            }
                        Button("Go", action: go).buttonStyle(PrimaryButtonStyle())
                            .disabled(PageJump(number, count: document.pageCount) == nil)
                            .accessibilityIdentifier("reader.jump")
                    }
                    .frame(idealWidth: 220).padding(20).presentationCompactAdaptation(.popover)
                    .onAppear { editing = true }
                }
            }
    }

    private func go() {
        guard let destination = PageJump(number, count: document.pageCount) else { return }
        jump = destination
        enteringPage = false
    }
}

struct PDFPreview: UIViewRepresentable {
    let document: PDFDocument
    @Binding var page: Int
    var jump: PageJump?

    func makeCoordinator() -> Coordinator { Coordinator(page: $page) }
    func makeUIView(context: Context) -> PDFView {
        let view = PDFView()
        view.delegate = context.coordinator
        view.displayMode = .singlePageContinuous
        view.displayDirection = .vertical
        view.autoScales = true
        view.displaysPageBreaks = true
        view.isInMarkupMode = false
        view.isFindInteractionEnabled = true
        view.backgroundColor = UIColor(Color.field)
        view.document = document
        NotificationCenter.default.addObserver(context.coordinator, selector: #selector(Coordinator.changed),
                                               name: .PDFViewPageChanged, object: view)
        return view
    }

    func updateUIView(_ view: PDFView, context: Context) {
        if view.document !== document { view.document = document }
        if let jump, context.coordinator.lastJump != jump, let destination = document.page(at: jump.page - 1) {
            context.coordinator.lastJump = jump
            view.go(to: destination)
        }
    }

    static func dismantleUIView(_ view: PDFView, coordinator: Coordinator) {
        NotificationCenter.default.removeObserver(coordinator)
        view.delegate = nil
        view.document = nil
    }

    final class Coordinator: NSObject, PDFViewDelegate {
        let page: Binding<Int>
        var lastJump: PageJump?
        init(page: Binding<Int>) { self.page = page }
        @objc func changed(_ notification: Notification) {
            guard let view = notification.object as? PDFView,
                  let current = view.currentPage, let document = view.document else { return }
            let index = document.index(for: current)
            guard index >= 0, index < document.pageCount, page.wrappedValue != index + 1 else { return }
            DispatchQueue.main.async { [weak self, weak view, weak current] in
                guard let current, view?.currentPage === current else { return }
                self?.page.wrappedValue = index + 1
            }
        }
        // Do not open external destinations embedded in a received file.
        func pdfViewWillClick(onLink sender: PDFView, with url: URL) {}
    }
}
