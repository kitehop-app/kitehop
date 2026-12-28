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
                    Button("Earlier messages") { loader.nextPage() }.disabled(loader.loading || loader.paging)
                }
                if chat.incoming == true {
                    ProgressView("Joining chat…").frame(maxWidth: .infinity)
                } else if !chat.grouped && chat.primary {
                    Text("Pair with a device first. Choose whether to connect to an existing device or add a new one.")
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
            .safeAreaInset(edge: .bottom) {
                if active {
                    Composer(chat: chat).frame(maxWidth: 760).disabled(loader.failed || loader.loading)
                }
            }
            .onChange(of: loader.batch.items.last?.id) { _ in scroll.scrollTo("bottom", anchor: .bottom) }
        }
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
        .sheet(item: $loader.selected) { MessageReader(item: $0).privateSurface() }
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
    let chat: Chat

    private var draft: String { model.drafts[chat.id] ?? "" }
    private var tooLong: Bool { draft.utf8.count > (attachment == nil ? 1 << 20 : 2048) }

    var body: some View {
        VStack(spacing: 8) {
            if chat.primary {
                Text("Visible to all paired devices").font(.caption).foregroundStyle(Color.muted)
            }
            if tooLong { Text("Shorten the message before sending.").font(.footnote).foregroundStyle(Color.hop) }
            if importing { ProgressView() }
            if let attachment {
                HStack(spacing: 12) {
                    AttachmentIcon(name: attachment.url.lastPathComponent)
                    Text(verbatim: attachment.url.lastPathComponent).lineLimit(2)
                    Spacer()
                    Button { self.attachment = nil } label: {
                        Image(systemName: "xmark.circle.fill").accessibilityLabel("Remove attachment")
                    }
                }.padding(.horizontal)
            }
            HStack(alignment: .bottom, spacing: 9) {
                Menu {
                    Button { showPhotos = true } label: { Label("Photos & Videos", systemImage: "photo") }
                    Button { showFiles = true } label: { Label("Files", systemImage: "folder") }
                } label: {
                    Image(systemName: "paperclip").font(.title3).foregroundStyle(.primary)
                        .frame(width: 44, height: 44).background(Color.field, in: Circle()).accessibilityLabel("Attach")
                }
                TextField("Send to \(chat.title)…", text: Binding(
                    get: { draft }, set: { model.drafts[chat.id] = $0 }), axis: .vertical)
                    .lineLimit(1...5).padding(.horizontal, 16).padding(.vertical, 11)
                    .background(Color.field, in: RoundedRectangle(cornerRadius: 22))
                Button(action: send) {
                    Image(systemName: "arrow.up").font(.title3.bold()).foregroundStyle(Color.onAmber)
                        .frame(width: 44, height: 44).background(Color.amber, in: Circle())
                }.disabled(tooLong || (attachment == nil && draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty))
                    .accessibilityLabel("Send")
            }.disabled(model.busy || importing)
        }.padding(.horizontal, 14).padding(.vertical, 8).background(Color.canvas)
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
