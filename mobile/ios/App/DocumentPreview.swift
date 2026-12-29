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
    private enum Content {
        case loading, image(UIImage), pdf(PDFDocument), text(String, Bool), quickLook, unavailable
    }
    @State private var content = Content.loading
    @State private var systemPreview: URL?
    @State private var page = 1
    @State private var sourceMode = false

    var body: some View {
        Group {
            switch content {
            case .loading:
                ProgressView()
            case .image(let image):
                ZoomPreview(image: image)
            case .pdf(let pdf):
                PDFPreview(document: pdf, page: $page)
                    .overlay(alignment: .topTrailing) {
                        Text(verbatim: "\(page) / \(pdf.pageCount)").font(.footnote.monospacedDigit())
                            .padding(.horizontal, 12).padding(.vertical, 7)
                            .background(.regularMaterial, in: Capsule()).padding(12)
                            .allowsHitTesting(false)
                    }
            case .text(let text, let markdown):
                VStack(spacing: 0) {
                    if markdown {
                        Picker("Display", selection: $sourceMode) {
                            Text("Preview").tag(false)
                            Text("Source").tag(true)
                        }.pickerStyle(.segmented).padding(.horizontal, 18).padding(.top, 8).tint(.hop)
                    }
                    MessageText(text: text, document: true, markdown: markdown && !sourceMode)
                }
            case .quickLook:
                Button { systemPreview = file.url } label: {
                    Label("Open in Quick Look", systemImage: "eye")
                }.buttonStyle(SecondaryButtonStyle())
            case .unavailable:
                Label("No preview available. Save or share the file to open it elsewhere.", systemImage: "doc")
                    .foregroundStyle(Color.muted).multilineTextAlignment(.center).padding(28)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Color.canvas)
        .quickLookPreview($systemPreview)
        .task(id: file.id) {
            let kind = PreviewKind(file.url.lastPathComponent)
            switch kind {
            case .image:
                let image = await Task.detached(priority: .userInitiated) {
                    file.thumbnail(maxPixel: 4096)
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
                content = QLPreviewController.canPreview(file.url as NSURL) ? .quickLook : .unavailable
            }
        }
    }
}

private struct ZoomPreview: UIViewRepresentable {
    let image: UIImage
    func makeUIView(context: Context) -> ImageViewport { ImageViewport(image: image) }
    func updateUIView(_ view: ImageViewport, context: Context) {}
}

final class ImageViewport: UIScrollView, UIScrollViewDelegate {
    private let photo: UIImageView
    private var viewport = CGSize.zero

    init(image: UIImage) {
        photo = UIImageView(image: image)
        super.init(frame: .zero)
        photo.frame = CGRect(origin: .zero, size: image.size)
        addSubview(photo)
        contentSize = image.size
        delegate = self
        contentInsetAdjustmentBehavior = .never
        showsVerticalScrollIndicator = false
        showsHorizontalScrollIndicator = false
        let tap = UITapGestureRecognizer(target: self, action: #selector(toggleZoom))
        tap.numberOfTapsRequired = 2
        addGestureRecognizer(tap)
    }

    required init?(coder: NSCoder) { nil }
    func viewForZooming(in scrollView: UIScrollView) -> UIView? { photo }
    func scrollViewDidZoom(_ scrollView: UIScrollView) { centerPhoto() }

    override func layoutSubviews() {
        super.layoutSubviews()
        guard bounds.width > 0, bounds.height > 0, photo.bounds.width > 0, photo.bounds.height > 0,
              bounds.size != viewport else { return }
        viewport = bounds.size
        let fit = min(viewport.width / photo.bounds.width, viewport.height / photo.bounds.height, 1)
        minimumZoomScale = fit
        maximumZoomScale = max(fit * 8, 2)
        zoomScale = fit
        centerPhoto()
        contentOffset = CGPoint(x: -contentInset.left, y: -contentInset.top)
    }

    private func centerPhoto() {
        let x = max(0, (bounds.width - photo.frame.width) / 2)
        let y = max(0, (bounds.height - photo.frame.height) / 2)
        contentInset = UIEdgeInsets(top: y, left: x, bottom: y, right: x)
    }

    @objc private func toggleZoom(_ tap: UITapGestureRecognizer) {
        let animated = !UIAccessibility.isReduceMotionEnabled
        if zoomScale > minimumZoomScale * 1.01 {
            setZoomScale(minimumZoomScale, animated: animated)
        } else {
            let point = tap.location(in: photo)
            let scale = min(maximumZoomScale, minimumZoomScale * 3)
            let w = bounds.width / scale, h = bounds.height / scale
            zoom(to: CGRect(x: point.x - w / 2, y: point.y - h / 2, width: w, height: h), animated: animated)
        }
    }
}

struct PDFPreview: UIViewRepresentable {
    let document: PDFDocument
    @Binding var page: Int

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
        view.document = document
        NotificationCenter.default.addObserver(context.coordinator, selector: #selector(Coordinator.changed),
                                               name: .PDFViewPageChanged, object: view)
        return view
    }

    func updateUIView(_ view: PDFView, context: Context) {
        if view.document !== document { view.document = document }
    }

    static func dismantleUIView(_ view: PDFView, coordinator: Coordinator) {
        NotificationCenter.default.removeObserver(coordinator)
        view.delegate = nil
        view.document = nil
    }

    final class Coordinator: NSObject, PDFViewDelegate {
        let page: Binding<Int>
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
