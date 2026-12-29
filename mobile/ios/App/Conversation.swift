import SwiftUI
import PhotosUI

// Sample the reader's position before leaving. Keyboard animations can
// move either edge first, even after the session has finished opening.
// Only a reader scroll or an explicit jump should release that decision.
final class ConversationViewport {
    var end: CGFloat?
    private var inputTop: CGFloat?
    private var pinned: Bool?
    private var offset: CGFloat?
    private var savedOffset: CGFloat?
    private var clamped = false

    private var atEnd: Bool {
        guard let end, let inputTop else { return false }
        return end <= inputTop + 1
    }

    var followsEnd: Bool { pinned ?? atEnd }

    func pause() {
        // An interruption can recur while the keyboard is still returning.
        if clamped, savedOffset != nil { return }
        // Also pick up non-drag scrolling such as a status bar tap.
        pinned = atEnd
        savedOffset = atEnd ? nil : offset
        clamped = false
    }

    func readerScrolled() {
        pinned = nil
        savedOffset = nil
    }

    func jumpToEnd() {
        pinned = true
        savedOffset = nil
    }

    // The viewport expands when the keyboard retracts. A short scroll back
    // can then exceed the new range. Restore it once it fits again.
    func measure(offset: CGFloat, limit: CGFloat) -> CGFloat? {
        self.offset = offset
        guard let target = savedOffset else { return nil }
        if limit + 1 < target {
            clamped = true
            return nil
        }
        guard clamped else { return nil }
        savedOffset = nil
        return abs(target - offset) > 1 ? target : nil
    }

    func moveInput(to top: CGFloat) -> Bool {
        defer { inputTop = top }
        guard let inputTop, top.rounded() < inputTop.rounded() else { return false }
        if pinned == nil { pinned = followsEnd }
        return followsEnd
    }
}

private struct ReadingPosition: ViewModifier {
    let viewport: ConversationViewport
    let newest: String?
    @State private var position = ScrollPosition()

    func body(content: Content) -> some View {
        content.scrollPosition($position)
            .defaultScrollAnchor(.bottom, for: .initialOffset)
            .onChange(of: newest) { _, _ in
                viewport.jumpToEnd()
                position.scrollTo(edge: .bottom)
            }
            .onScrollPhaseChange { _, phase in
                if phase == .interacting || phase == .animating { viewport.readerScrolled() }
            }
            .onScrollGeometryChange(for: ScrollGeometry.self) { $0 } action: { _, geometry in
                let offset = geometry.contentOffset.y + geometry.contentInsets.top
                let limit = geometry.contentSize.height - geometry.containerSize.height
                if let target = viewport.measure(offset: offset, limit: limit) {
                    position.scrollTo(y: target)
                }
            }
    }
}

struct Conversation: View {
    @Environment(\.scenePhase) private var phase
    @State private var viewport = ConversationViewport()
    @EnvironmentObject private var model: SampleModel
    @EnvironmentObject private var nav: Navigation
    @StateObject private var loader = HistoryLoader()
    let chat: Chat
    let directory: ChatDirectory

    var body: some View {
        let request = HistoryRequest(directory: directory, scope: chat.id, pages: loader.pages, session: model.historySession)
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
                Color.clear.frame(height: 1)
                    .onGeometryChange(for: CGFloat.self) { $0.frame(in: .global).maxY } action: { viewport.end = $0 }
                    .onDisappear { viewport.end = nil }
                    .id("bottom")
            }
            // The first real history page gets its own native initial anchor.
            // Subsequent edits, paging and resumes keep the reader's position.
            .modifier(ReadingPosition(viewport: viewport, newest: loader.batch.items.last?.id))
            .id(loader.batch.items.isEmpty)
            .safeAreaInset(edge: .top, spacing: 0) {
                Color.clear.frame(height: 26).allowsHitTesting(false).accessibilityHidden(true)
            }
            .conversationBar {
                if active && chat.isDissolved {
                    Label("Dissolved · Read only on this device", systemImage: "lock")
                        .font(.subheadline).foregroundStyle(Color.muted).padding()
                        .frame(maxWidth: .infinity)
                        .background {
                            if #available(iOS 26, *) {
                                ConversationFade(edge: .bottom)
                            } else {
                                Color.clear.background(.regularMaterial)
                            }
                        }
                } else if active {
                    Composer(chat: chat)
                        .frame(maxWidth: 760).disabled(loader.failed || loader.loading)
                        .onGeometryChange(for: CGFloat.self) { $0.frame(in: .global).minY } action: { top in
                            if viewport.moveInput(to: top) { scroll.scrollTo("bottom", anchor: .bottom) }
                        }
                        .frame(maxWidth: .infinity)
                        .background { ConversationFade(edge: .bottom) }
                }
            }
            .onChange(of: phase == .active && model.directory != nil) { _, live in
                if !live { viewport.pause() }
                else if viewport.followsEnd { scroll.scrollTo("bottom", anchor: .bottom) }
            }
        }
        .conversationHeader(hasAdd: !chat.isDissolved) {
            heading(active)
        } actions: {
            actions(active)
        }
        .task(id: model.directory == nil ? nil : request) {
            guard model.directory != nil else { return }
            await loader.watch(request, using: model)
        }
        .sheet(item: $loader.selected) { MessageReader(item: $0) }
    }
    private func heading(_ active: Bool) -> some View {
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

    @ViewBuilder private func actions(_ active: Bool) -> some View {
        Button { nav.stack.append(.history(chat.id)) } label: {
            Image(systemName: "magnifyingglass").accessibilityLabel("Search this chat")
        }.disabled(!active)
        if !chat.isDissolved {
            Button {
                if chat.primary { nav.pairing = true }
                else { nav.stack.append(.invite(chat.id, nil)) }
            } label: {
                Image(systemName: "plus").accessibilityLabel(chat.primary ? LocalizedStringKey("Add Device") : "Invite Devices")
            }.disabled(!directory.canAdd(to: chat, removed: loader.batch.removed))
        }
    }

}

private extension View {
    @ViewBuilder func conversationHeader<Title: View, Actions: View>(
        hasAdd: Bool, @ViewBuilder title: () -> Title, @ViewBuilder actions: () -> Actions
    ) -> some View {
        if #available(iOS 26, *) {
            safeAreaBar(edge: .top, spacing: 0) {
                ConversationHeader(hasAdd: hasAdd, title: title(), actions: actions())
            }
        } else {
            toolbarBackground(.hidden, for: .navigationBar)
                .overlay(alignment: .top) { ConversationFade(edge: .top).frame(height: 0) }
                .toolbar {
                    ToolbarItem(placement: .principal) { title() }
                    ToolbarItemGroup(placement: .navigationBarTrailing) { actions() }
                }
        }
    }

    @ViewBuilder func conversationBar<Bar: View>(@ViewBuilder _ controls: () -> Bar) -> some View {
        if #available(iOS 26, *) {
            safeAreaBar(edge: .bottom, spacing: 0) { controls() }
                .scrollEdgeEffectStyle(.soft, for: .vertical)
        } else {
            safeAreaInset(edge: .bottom, spacing: 0) { controls() }
        }
    }
}

@available(iOS 26, *)
private struct ConversationHeader<Title: View, Actions: View>: View {
    @Environment(\.dismiss) private var dismiss
    let hasAdd: Bool
    let title: Title
    let actions: Actions

    var body: some View {
        ZStack {
            HStack(spacing: 0) {
                Button { dismiss() } label: {
                    Image(systemName: "chevron.backward").fontWeight(.semibold)
                        .frame(width: 44, height: 44).contentShape(Circle())
                }
                .accessibilityLabel("Back")
                .glassEffect(.regular.interactive(), in: Circle())
                Spacer(minLength: 0)
                HStack(spacing: 10) { actions }
                    .buttonStyle(ConversationActionStyle())
                    .glassEffect(.regular.interactive(), in: Capsule())
            }
            .buttonStyle(.plain)
            .font(.system(size: 20, weight: .medium))
            .foregroundStyle(Color.controlInk)
            title.font(.body).padding(.horizontal, hasAdd ? 104 : 50)
        }
        .padding(.horizontal, 20).padding(.bottom, 10)
        .background { ConversationFade(edge: .top) }
        .background { SystemBackSwipe().frame(width: 0, height: 0) }
    }
}

private struct ConversationActionStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        Action(configuration: configuration)
    }

    private struct Action: View {
        @Environment(\.isEnabled) private var enabled
        let configuration: ButtonStyleConfiguration

        var body: some View {
            configuration.label.frame(width: 44, height: 44).contentShape(Circle())
                .opacity(!enabled ? 0.35 : (configuration.isPressed ? 0.6 : 1))
        }
    }
}

@available(iOS 26, *)
private struct SystemBackSwipe: UIViewControllerRepresentable {
    func makeUIViewController(context: Context) -> Controller { Controller() }
    func updateUIViewController(_ controller: Controller, context: Context) {}
    static func dismantleUIViewController(_ controller: Controller, coordinator: ()) { controller.restore() }

    final class Controller: UIViewController, UIGestureRecognizerDelegate {
        private weak var pop: UIGestureRecognizer?
        private weak var original: UIGestureRecognizerDelegate?
        private weak var page: UIViewController?
        private var enabled = false

        override func viewDidAppear(_ animated: Bool) {
            super.viewDidAppear(animated)
            guard let nav = navigationController, let top = nav.topViewController,
                  let container = top.viewIfLoaded, view.isDescendant(of: container),
                  let gesture = nav.interactivePopGestureRecognizer, gesture.delegate !== self else { return }
            // Two SwiftUI hosts may overlap during an interactive transition.
            // Hand back the recognizer before capturing the system delegate.
            (gesture.delegate as? Controller)?.restore()
            page = top
            pop = gesture
            original = gesture.delegate
            enabled = gesture.isEnabled
            gesture.delegate = self
            gesture.isEnabled = true
        }

        override func viewDidDisappear(_ animated: Bool) {
            super.viewDidDisappear(animated)
            restore()
        }

        func restore() {
            guard let pop, pop.delegate === self else { return }
            pop.delegate = original
            if navigationController?.topViewController === page { pop.isEnabled = enabled }
            self.pop = nil
            page = nil
        }

        func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
            guard let nav = navigationController, let page, nav.topViewController === page,
                  nav.presentedViewController == nil, page.presentedViewController == nil else { return false }
            return nav.viewControllers.count > 1 && nav.transitionCoordinator == nil && view.window != nil
        }
    }
}

// Use just one blur behind the controls. The decorative layers never
// change the space reserved for the keyboard or the first and last messages.
private struct ConversationFade: View {
    let edge: VerticalEdge
    @Environment(\.accessibilityReduceTransparency) private var opaque

    var body: some View {
        GeometryReader { bounds in
            if opaque {
                Color.canvas
            } else if edge == .top {
                LinearGradient(stops: [
                    .init(color: .canvas.opacity(0.85), location: 0),
                    .init(color: .canvas.opacity(0.60), location: 0.50),
                    .init(color: .canvas.opacity(0.25), location: 0.85),
                    .init(color: .canvas.opacity(0), location: 1)
                ], startPoint: .top, endPoint: .bottom)
                .frame(height: bounds.size.height)
                .background {
                    if #unavailable(iOS 26) {
                        Rectangle().fill(.thinMaterial)
                            .mask(LinearGradient(colors: [.black, .black.opacity(0.8), .clear],
                                                 startPoint: .top, endPoint: .bottom))
                    }
                }
            } else {
                let rise: CGFloat = 26
                let height = bounds.size.height + rise
                LinearGradient(stops: [
                    .init(color: .canvas.opacity(0), location: 0),
                    .init(color: .canvas.opacity(0.48), location: rise / height),
                    .init(color: .canvas.opacity(0.73), location: 1)
                ], startPoint: .top, endPoint: .bottom)
                .frame(height: height)
                .offset(y: -rise)
            }
        }
        .ignoresSafeArea(.container, edges: edge == .top ? .top : .bottom)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}

private struct MessageShareSheet: UIViewControllerRepresentable {
    let text: String

    func makeUIViewController(context: Context) -> UIActivityViewController {
        UIActivityViewController(activityItems: [text], applicationActivities: nil)
    }

    func updateUIViewController(_ controller: UIActivityViewController, context: Context) {}
}

private struct MessageBubble: View {
    @State private var sharing = false
    let item: HistoryItem
    let open: () -> Void

    var body: some View {
        VStack(alignment: item.mine ? .trailing : .leading, spacing: 0) {
            HStack(spacing: 7) {
                if item.mine { Text(item.message.date, style: .time) }
                Image(systemName: item.mine ? "iphone" : "desktopcomputer")
                    .foregroundStyle(item.mine ? Color.controlInk : .muted)
                Text(verbatim: item.author).fontWeight(.semibold).lineLimit(1)
                if !item.mine { Text(item.message.date, style: .time) }
            }.font(.footnote).foregroundStyle(Color.muted).padding(.top, 5).padding(.bottom, 8)
            if let name = item.message.file {
                Button(action: open) {
                    if item.reservesPhotoTile {
                        Color.field.frame(maxWidth: 300).aspectRatio(1.6, contentMode: .fit)
                            .overlay {
                                if item.file?.complete == true {
                                    AttachmentImage(item: item)
                                } else {
                                    VStack(spacing: 8) {
                                        Image(systemName: item.chat.isDissolved ? "lock" : "arrow.down.circle")
                                            .font(.title)
                                        Text(verbatim: safeName(name)).font(.subheadline).lineLimit(1)
                                        if let size = item.file?.formatted, !size.isEmpty {
                                            Text(verbatim: size).font(.caption).foregroundStyle(Color.muted)
                                        }
                                    }.padding(12)
                                }
                            }.clipShape(RoundedRectangle(cornerRadius: 16))
                    } else {
                        HStack(spacing: 12) {
                            AttachmentIcon(name: name)
                            VStack(alignment: .leading, spacing: 5) {
                                Text(verbatim: safeName(name)).font(.headline).lineLimit(2)
                                Text(verbatim: item.file?.formatted ?? "").font(.footnote).foregroundStyle(Color.muted)
                            }
                            Image(systemName: item.file?.complete == true ? "chevron.right" : item.chat.isDissolved ? "lock" : "arrow.down.circle")
                                .foregroundStyle(Color.muted)
                        }.padding(14).background(Color.field, in: RoundedRectangle(cornerRadius: 18))
                    }
                }.buttonStyle(.plain).accessibilityLabel(safeName(name))
                    .modifier(AttachmentCopyMenu(item: item))
            }
            if let text = item.message.text, !text.isEmpty {
                MessageText(text: text, outgoing: item.mine, bubbleDate: item.message.date,
                            shareMessage: { sharing = true })
                    .sheet(isPresented: $sharing) { MessageShareSheet(text: text) }
                    .padding(.top, item.message.file == nil ? 0 : 8)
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
        VStack(spacing: 4) {
            if tooLong {
                Text("Shorten the message before sending.").font(.footnote).foregroundStyle(.red)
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
                }.accessibilityLabel("Attach").disabled(model.busy)
                let destination: LocalizedStringKey = "Send to \(chat.title)…"
                // Keep focus while the store reopens. Only actions require a live session.
                TextField(destination, text: Binding(get: { draft }, set: { model.drafts[chat.id] = $0 }),
                          prompt: Text(destination).foregroundColor(.primary.opacity(0.68)), axis: .vertical)
                    .textFieldStyle(.plain).lineLimit(1...5).tint(.hop)
                    .padding(.vertical, 9).frame(maxWidth: .infinity, minHeight: 44)
                    .accessibilityHint(chat.primary ? Text("Visible to all paired devices") : Text(verbatim: chat.title))
                Button(action: send) {
                    Image(systemName: "arrow.up").font(.title3.bold()).foregroundStyle(Color.onControl)
                        .frame(width: 40, height: 40).background(Color.controlInk, in: Circle())
                        .frame(width: 44, height: 44).contentShape(Circle())
                }.disabled(model.busy || tooLong || (attachment == nil && draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty))
                    .accessibilityLabel("Send")
            }.disabled(importing)
        }
        .padding(6)
        .modifier(ComposerGlass())
        .padding(.horizontal, 13).padding(.vertical, 6)
        .photosPicker(isPresented: $showPhotos, selection: $photo, matching: .any(of: [.images, .videos]))
        .fileImporter(isPresented: $showFiles, allowedContentTypes: [.item]) { result in
            guard case .success(let url) = result else { return }
            prepare { try await Task.detached { try Attachment.stage(url) }.value }
        }
        .onChange(of: photo) { _, selected in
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
        guard let directory = model.directory, let current = directory.chat(chat.id),
              current.device == chat.device, directory.canManage(current) else { return }
        let text = draft
        let request: DeviceRequest
        if let attachment {
            request = .sendFile(chat: chat.id, file: attachment.url, caption: text)
        } else {
            request = .api(chat.path + "/messages", ChatInput(text: text))
        }
        model.submit(request, returning: Receipt.self) { [attachment] _ in
            if let current = model.directory?.chat(chat.id), current.device == chat.device,
               let target = model.directory?.shareTarget(for: current),
               directory.shareTarget(for: chat)?.id == target.id { ShareSuggestions.sent(target) }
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
