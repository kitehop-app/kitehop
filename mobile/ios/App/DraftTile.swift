import SwiftUI
import UniformTypeIdentifiers
import PDFKit

enum TileShape {
    static let height: CGFloat = 92
    static let mask = RoundedRectangle(cornerRadius: 18, style: .continuous)

    static func width(_ size: CGSize?) -> CGFloat {
        guard let size, size.width > 0, size.height > 0 else { return height }
        return height * min(max(size.width / size.height, 3 / 4), 16 / 9)
    }
}

private enum DraftSample: @unchecked Sendable {
    case photo(UIImage), page(UIImage), excerpt(String), file

    static func read(_ file: Attachment) -> (Self, String) {
        let url = file.url
        let count = (try? url.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0
        let bytes = ByteCountFormatter.string(fromByteCount: Int64(count), countStyle: .file)
        let kind = UTType(filenameExtension: url.pathExtension)
        if kind?.conforms(to: .image) == true, let image = file.thumbnail() {
            return (.photo(image), bytes)
        }
        if kind == .pdf, count <= 16 * 1024 * 1024, let page = PDFDocument(url: url)?.page(at: 0) {
            return (.page(page.thumbnail(of: CGSize(width: 170, height: 96), for: .cropBox)), bytes)
        }
        if kind?.conforms(to: .text) == true || ["md", "mdx", "log", "json", "csv"].contains(url.pathExtension.lowercased()),
           let handle = try? FileHandle(forReadingFrom: url) {
            defer { try? handle.close() }
            if let data = try? handle.read(upToCount: 1024), !data.contains(0) {
                let text = String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
                if !text.isEmpty { return (.excerpt(text), bytes) }
            }
        }
        return (.file, bytes)
    }
}

struct DraftTile: View {
    let file: Attachment
    let remove: () -> Void
    @State private var sample: DraftSample?
    @State private var bytes = ""
    private var name: String { file.url.lastPathComponent }
    private var width: CGFloat {
        if case let .photo(image) = sample { return TileShape.width(image.size) }
        return TileShape.height
    }

    var body: some View {
        ZStack(alignment: .topTrailing) {
            Color.field.overlay {
                switch sample {
                case .photo(let image): Image(uiImage: image).resizable().scaledToFill()
                case nil: ProgressView().controlSize(.small)
                default: document
                }
            }
            .frame(width: width, height: TileShape.height)
            .clipShape(TileShape.mask)
            .overlay(TileShape.mask.strokeBorder(Color.primary.opacity(0.12), lineWidth: 1))
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(Text(verbatim: name + " " + bytes))
            Button(action: remove) {
                Image(systemName: "xmark").font(.system(size: 10, weight: .bold))
                    .foregroundStyle(Color.primary).frame(width: 24, height: 24)
                    .background(Color.panel, in: Circle())
                    .overlay(Circle().strokeBorder(Color.primary.opacity(0.14)))
                    .padding(1).frame(width: 44, height: 44, alignment: .topTrailing).contentShape(Rectangle())
            }.buttonStyle(.plain).accessibilityLabel("Remove attachment").accessibilityValue(name)
        }
        .task(id: file.id) {
            let result = await Task.detached(priority: .utility) { DraftSample.read(file) }.value
            guard !Task.isCancelled else { return }
            sample = result.0
            bytes = result.1
        }
    }

    private var document: some View {
        VStack(alignment: .leading, spacing: 3) {
            Color.panel.overlay {
                switch sample {
                case let .page(page): Image(uiImage: page).resizable().scaledToFit()
                case let .excerpt(text): Text(verbatim: text.split(whereSeparator: \.isNewline).prefix(3).joined(separator: "\n")).font(.system(size: 8, design: .monospaced))
                    .lineLimit(3).padding(.trailing, 16).padding(.horizontal, 3)
                    .frame(maxWidth: .infinity, alignment: .leading)
                default: Image(systemName: "doc").font(.callout)
                }
            }.frame(height: 30).clipShape(RoundedRectangle(cornerRadius: 7))
            Text(verbatim: name).font(.system(size: 11, weight: .medium)).lineLimit(2).truncationMode(.middle).fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, minHeight: 26, alignment: .topLeading)
            HStack(spacing: 2) {
                Text(verbatim: String(file.url.pathExtension.prefix(5)).uppercased())
                Spacer(minLength: 1)
                Text(verbatim: bytes)
            }.font(.system(size: 9)).lineLimit(1).minimumScaleFactor(0.75).foregroundStyle(Color.muted)
        }.padding(8)
    }
}
