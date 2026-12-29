import Foundation
import UniformTypeIdentifiers

enum ShareImport {
    case file(String), fileURL, url, text(String)

    static func item(_ provider: NSItemProvider) -> Self? {
        let types = provider.registeredTypeIdentifiers.compactMap { UTType($0) }
        let file = types.contains { $0.conforms(to: .fileURL) }
        if !file && types.contains(where: { $0.conforms(to: .url) }) { return .url }
        let documents = types.filter { $0.conforms(to: .data) && !$0.conforms(to: .url) }
        if let type = documents.first {
            if !file, provider.suggestedName == nil, documents.allSatisfy({ $0.conforms(to: .plainText) }) {
                return .text(type.identifier)
            }
            return .file(type.identifier)
        }
        return file ? .fileURL : nil
    }

    private static func copyGrantedFile(_ url: URL, raw: Bool, save: (ShareQueue.Payload?) -> Void) {
        guard url.isFileURL, url.host == nil || url.host == "" || url.host == "localhost" else {
            save(nil)
            return
        }
        let scoped = !raw && url.startAccessingSecurityScopedResource()
        defer { if scoped { url.stopAccessingSecurityScopedResource() } }
        save(acceptsFile(url, raw: raw, scoped: scoped) ? .file(url) : nil)
    }

    // A provider can materialize an ordinary file in our temporary folder.
    // URL bytes alone grant no access outside it, even on a simulator.
    static func acceptsFile(_ url: URL, raw: Bool, scoped: Bool) -> Bool {
        let path = url.resolvingSymlinksInPath().path
        func inside(_ folder: URL) -> Bool {
            path.hasPrefix(folder.resolvingSymlinksInPath().path + "/")
        }
        let files = FileManager.default
        let inTemporaryDirectory = inside(files.temporaryDirectory)
        guard !inside(Bundle.main.bundleURL),
              files.containerURL(forSecurityApplicationGroupIdentifier: ShareQueue.group).map(inside) != true else {
            return false
        }
        return inTemporaryDirectory || (!raw && scoped && !inside(URL(fileURLWithPath: NSHomeDirectory())))
    }

    static func stage(_ item: Self, from provider: NSItemProvider, in queue: ShareQueue,
                      for target: ShareTarget) async throws {
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            @Sendable func save(_ payload: ShareQueue.Payload?) {
                do {
                    guard let payload else { throw ShareQueue.Failure.invalidItem }
                    try queue.enqueue(payload, for: target)
                    continuation.resume()
                } catch { continuation.resume(throwing: error) }
            }

            switch item {
            case .file(let type):
                provider.loadFileRepresentation(forTypeIdentifier: type) { url, _ in
                    // The provider can unlink the temporary file immediately when this callback returns.
                    save(url.map(ShareQueue.Payload.file))
                }
            case .fileURL:
                // Request this exact representation, never a parallel web URL.
                // Older hosts supply NSURL directly, modern writers can supply
                // a system archive. Plain URL bytes alone cannot grant access.
                let type = UTType.fileURL.identifier
                provider.loadItem(forTypeIdentifier: type, options: nil) { value, _ in
                    if let url = value as? URL {
                        copyGrantedFile(url, raw: false, save: save)
                    } else if let data = value as? Data {
                        if let url = URL(dataRepresentation: data, relativeTo: nil), url.isFileURL {
                            copyGrantedFile(url, raw: true, save: save)
                        } else if let url = try? NSURL.object(withItemProviderData: data, typeIdentifier: type) {
                            copyGrantedFile(url as URL, raw: false, save: save)
                        } else { save(nil) }
                    } else { save(nil) }
                }
            case .url:
                provider.loadObject(ofClass: NSURL.self) { value, _ in
                    guard let url = value as? URL, !url.isFileURL else { save(nil); return }
                    save(.text(url.absoluteString))
                }
            case .text(let type):
                // A plain text file and a text selection can advertise the
                // exact same type. Preserve the original representation.
                provider.loadItem(forTypeIdentifier: type, options: nil) { value, _ in
                    if let url = value as? URL {
                        copyGrantedFile(url, raw: false, save: save)
                    } else if let text = value as? String {
                        save(.text(text))
                    } else if let data = value as? Data,
                              let text = try? NSString.object(withItemProviderData: data, typeIdentifier: type) {
                        save(.text(text as String))
                    } else { save(nil) }
                }
            }
        }
    }
}
