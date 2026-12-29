import SwiftUI
import PhotosUI

struct Conversation: View {
    @EnvironmentObject private var model: SampleModel
    @EnvironmentObject private var nav: Navigation
    @StateObject private var loader = HistoryLoader()
    let chat: Chat
    let directory: ChatDirectory

    var body: some View {
        let request = HistoryRequest(directory: directory, scope: chat.id, pages: loader.pages)
        let active = directory.membership(chat) != nil && !loader.batch.removed
        ScrollViewReader { scroll in
            PaddedPage {
                if active && loader.batch.more {
                    Button("Earlier messages") { loader.nextPage() }.buttonStyle(SecondaryButtonStyle())
                        .frame(maxWidth: .infinity).disabled(loader.loading || loader.paging)
                }
                if chat.incoming == true {
                    ProgressView("Joining chat…").frame(maxWidth: .infinity)
                } else if !chat.grouped && chat.primary {
                    Text("Pair with a nearby device to send your first message.")
                        .foregroundStyle(Color.muted).padding(.top, 35)
                    Button("Add Device") { nav.pairing = true }.buttonStyle(PrimaryButtonStyle()).disabled(!directory.canAddDevices)
                } else if !chat.grouped {
                    Text("This chat is unavailable.")
                } else if loader.failed {
                    Text("Could not load history. Retrying…")
                } else if !active {
                    Text("This device is no longer paired.")
                } else if loader.batch.items.isEmpty {
                    if loader.loading { ProgressView().frame(maxWidth: .infinity) }
                    else { Text("No messages yet.").foregroundStyle(Color.muted).frame(maxWidth: .infinity) }
                }
                ForEach(active ? loader.batch.items : []) { item in
                    MessageBubble(item: item) { loader.selected = item }
                }
                Color.clear.frame(height: 1).id("bottom")
            }
            .safeAreaInset(edge: .top, spacing: 0) {
                Color.clear.frame(height: NavigationFade.depth + 6).allowsHitTesting(false)
            }
            .safeAreaInset(edge: .bottom, spacing: 0) {
                if active {
                    Composer(chat: chat) { scroll.scrollTo("bottom", anchor: .bottom) }
                        .frame(maxWidth: 760).disabled(loader.failed || loader.loading)
                }
            }
            .onChange(of: loader.batch.items.last?.id) { _ in scroll.scrollTo("bottom", anchor: .bottom) }
        }
        .toolbarBackground(.hidden, for: .navigationBar)
        .overlay(alignment: .top) { NavigationFade() }
        .toolbar {
            ToolbarItem(placement: .principal) {
                Button { nav.stack.append(.members(chat.id)) } label: {
                    VStack(spacing: 3) {
                        Text(verbatim: chat.title).font(.headline).lineLimit(1)
                        let count = directory.members(chat).count
                        if active {
                            Group {
                                if count == 1 { Text("1 device") } else { Text("\(count) devices") }
                            }.font(.caption).foregroundStyle(Color.muted)
                        }
                    }
                }.buttonStyle(.plain).disabled(!active).accessibilityHint("Chat members")
            }
            ToolbarItemGroup(placement: .navigationBarTrailing) {
                Button { nav.stack.append(.history(chat.id)) } label: {
                    Image(systemName: "magnifyingglass").accessibilityLabel("Search this chat")
                }.disabled(!active)
                Button {
                    if chat.primary { nav.pairing = true }
                    else { nav.stack.append(.invite(chat.id, nil)) }
                } label: {
                    Image(systemName: "plus").accessibilityLabel(chat.primary ? LocalizedStringKey("Add Device") : "Invite Devices")
                }.disabled(!directory.canAdd(to: chat, removed: loader.batch.removed))
            }
        }
        .task(id: request) { await loader.watch(request, using: model) }
        .sheet(item: $loader.selected) { MessageReader(item: $0) }
    }
}

// The background reaches behind the actual navigation and status bars.
// Fade just below the controls, leaving the scrollable content interactive.
private struct NavigationFade: View {
    static let depth: CGFloat = 20
    @Environment(\.accessibilityReduceTransparency) private var opaque

    var body: some View {
        VStack(spacing: 0) {
            Color.canvas.frame(height: 1).background(Color.canvas, ignoresSafeAreaEdges: .top)
            if !opaque {
                LinearGradient(colors: [.canvas, .clear], startPoint: .top, endPoint: .bottom)
                    .frame(height: Self.depth - 1)
            }
        }.allowsHitTesting(false).accessibilityHidden(true)
    }
}

private struct MessageBubble: View {
    let item: HistoryItem
    let open: () -> Void

    var body: some View {
        VStack(alignment: item.mine ? .trailing : .leading, spacing: 8) {
            HStack(spacing: 7) {
                if item.mine { Text(item.message.date, style: .time) }
                Image(systemName: item.mine ? "iphone" : "desktopcomputer")
                    .foregroundStyle(item.mine ? Color.hop : .sky)
                Text(verbatim: item.author).fontWeight(.semibold).lineLimit(1)
                if !item.mine { Text(item.message.date, style: .time) }
            }.font(.footnote).foregroundStyle(Color.muted).padding(.top, 5)
            if let name = item.message.file {
                Button(action: open) {
                    if item.isPhoto && item.file?.complete == true && (item.file?.size ?? .max) <= 8 * 1024 * 1024 {
                        Color.field.frame(maxWidth: 300).aspectRatio(1.6, contentMode: .fit)
                            .overlay { AttachmentImage(item: item) }.clipShape(RoundedRectangle(cornerRadius: 16))
                    } else {
                        HStack(spacing: 12) {
                            AttachmentIcon(name: name)
                            VStack(alignment: .leading, spacing: 5) {
                                Text(verbatim: safeName(name)).font(.headline).lineLimit(2)
                                Text(verbatim: item.file?.formatted ?? "").font(.footnote).foregroundStyle(Color.muted)
                            }
                            Image(systemName: item.file?.complete == true ? "chevron.right" : "arrow.down.circle")
                                .foregroundStyle(Color.muted)
                        }.padding(14).background(Color.field, in: RoundedRectangle(cornerRadius: 18))
                    }
                }.buttonStyle(.plain).accessibilityLabel(safeName(name))
            }
            if let text = item.message.text, !text.isEmpty {
                Text(verbatim: text).textSelection(.enabled)
                    .foregroundStyle(item.mine ? Color.onAmber : .primary)
                    .padding(.horizontal, 15).padding(.vertical, 11)
                    .background(item.mine ? Color.amber : .field, in: RoundedRectangle(cornerRadius: 19))
                    .contextMenu { Button("Copy") { UIPasteboard.general.string = text } }
            }
        }
        .padding(item.mine ? .leading : .trailing, 42)
        .frame(maxWidth: .infinity, alignment: item.mine ? .trailing : .leading)
    }
}

private struct Composer: View {
    @EnvironmentObject private var model: SampleModel
    @State private var showFiles = false
    @State private var showPhotos = false
    @State private var importing = false
    @State private var photo: PhotosPickerItem?
    @State private var attachment: Attachment?
    @FocusState private var focused: Bool
    @State private var previousTop: Int?
    let chat: Chat
    let revealLatest: () -> Void

    private var draft: String { model.drafts[chat.id] ?? "" }
    private var tooLong: Bool { draft.utf8.count > (attachment == nil ? 1 << 20 : 2048) }

    var body: some View {
        VStack(spacing: 4) {
            if tooLong {
                Text("Shorten the message before sending.").font(.footnote).foregroundStyle(Color.hop)
                    .padding(.horizontal, 14).padding(.top, 8)
            }
            if importing { ProgressView().padding(.top, 10) }
            if let attachment {
                HStack(spacing: 12) {
                    AttachmentIcon(name: attachment.url.lastPathComponent)
                    Text(verbatim: attachment.url.lastPathComponent).lineLimit(2)
                    Spacer()
                    Button { self.attachment = nil } label: {
                        Image(systemName: "xmark.circle.fill").frame(width: 44, height: 44)
                            .accessibilityLabel("Remove attachment")
                    }
                }.padding(.leading, 12).padding(.top, 6)
            }
            HStack(alignment: .bottom, spacing: 6) {
                Menu {
                    Button { showPhotos = true } label: { Label("Photos & Videos", systemImage: "photo") }
                    Button { showFiles = true } label: { Label("Files", systemImage: "folder") }
                } label: {
                    Image(systemName: "plus").font(.title2.weight(.medium)).foregroundStyle(Color.primary)
                        .frame(width: 44, height: 44).contentShape(Circle())
                }.accessibilityLabel("Attach")
                let destination: LocalizedStringKey = "Send to \(chat.title)…"
                TextField(destination, text: Binding(get: { draft }, set: { model.drafts[chat.id] = $0 }),
                          prompt: Text(destination).foregroundColor(.primary.opacity(0.68)), axis: .vertical)
                    .textFieldStyle(.plain).focused($focused).lineLimit(1...5)
                    .padding(.vertical, 9).frame(maxWidth: .infinity, minHeight: 44)
                    .accessibilityHint(chat.primary ? Text("Visible to all paired devices") : Text(verbatim: chat.title))
                Button(action: send) {
                    Image(systemName: "arrow.up").font(.title3.bold()).foregroundStyle(Color.onAmber)
                        .frame(width: 40, height: 40).background(Color.amber, in: Circle())
                        .frame(width: 44, height: 44).contentShape(Circle())
                }.disabled(tooLong || (attachment == nil && draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty))
                    .accessibilityLabel("Send")
            }.disabled(model.busy || importing)
        }
        .padding(6)
        .modifier(ComposerGlass())
        .padding(.horizontal, 13).padding(.vertical, 6)
        .onGeometryChange(for: Int.self) { Int($0.frame(in: .global).minY.rounded()) } action: { top in
            // The two-value geometry callback requires iOS 18.
            defer { previousTop = top }
            if let previousTop, top < previousTop, focused || importing || attachment != nil { revealLatest() }
        }
        .photosPicker(isPresented: $showPhotos, selection: $photo, matching: .any(of: [.images, .videos]))
        .fileImporter(isPresented: $showFiles, allowedContentTypes: [.item]) { result in
            guard case .success(let url) = result else { return }
            prepare { try await Task.detached { try Attachment.stage(url) }.value }
        }
        .onChange(of: photo) { selected in
            guard let selected else { return }
            photo = nil
            prepare { try await selected.loadTransferable(type: Attachment.self) }
        }
    }

    private func prepare(_ load: @escaping () async throws -> Attachment?) {
        importing = true
        Task {
            defer { importing = false }
            do {
                guard let ready = try await load() else { throw DeviceStore.Failure.operation }
                attachment = ready
            } catch { model.actionError = "Could not open this attachment." }
        }
    }

    private func send() {
        let text = draft
        let request: DeviceRequest
        if let attachment {
            request = .sendFile(chat: chat.id, file: attachment.url, caption: text)
        } else {
            request = .api(chat.path + "/messages", ChatInput(text: text))
        }
        model.submit(request, returning: Receipt.self) { [attachment] _ in
            if model.drafts[chat.id] == text { model.drafts[chat.id] = nil }
            if self.attachment === attachment { self.attachment = nil }
        }
    }
}

private struct ComposerGlass: ViewModifier {
    @Environment(\.accessibilityReduceTransparency) private var opaque
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.colorScheme) private var scheme
    private let shape = RoundedRectangle(cornerRadius: 28, style: .continuous)

    @ViewBuilder func body(content: Content) -> some View {
        if opaque {
            content.background(Color.field, in: shape)
        } else if #available(iOS 26, *) {
            content.background(.white.opacity(scheme == .dark ? 0.04 : 0.12), in: shape)
                .glassEffect(.regular.interactive(!reduceMotion), in: shape)
        } else {
            content.background(.regularMaterial, in: shape)
                .overlay(shape.stroke(Color.primary.opacity(0.1), lineWidth: 0.75).allowsHitTesting(false))
                .shadow(color: .black.opacity(0.08), radius: 8, y: 3)
        }
    }
}
