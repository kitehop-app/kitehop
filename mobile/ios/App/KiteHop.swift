import SwiftUI

@main
struct KiteHopSample: App {
    var body: some Scene {
        WindowGroup {
            if ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] == nil { KiteHopView() }
        }
    }
}

enum Route: Hashable {
    case conversation(String), history(String?), device(String), members(String)
    case choose(String?), invite(String?, String?)
    case diagnostics, about, privacy
}

@MainActor
final class Navigation: ObservableObject {
    @Published var tab = MainTab.messages
    @Published var stack: [Route] = []
    @Published var pairing = false

    func reconcile(with directory: ChatDirectory) {
        if let index = stack.firstIndex(where: { route in
            switch route {
            case let .conversation(id), let .members(id), let .history(id?):
                return directory.chat(id) == nil
            case let .invite(id?, _):
                return directory.chat(id)?.isDissolved != false
            default: return false
            }
        }) {
            stack.removeSubrange(index...)
        }
    }

    func open(_ chat: Chat) {
        tab = .messages
        stack = [.conversation(chat.id)]
    }
}

private struct KiteHopView: View {
    @Environment(\.scenePhase) private var phase
    @StateObject private var model = SampleModel()
    @StateObject private var nav = Navigation()
    @StateObject private var inbox = ShareInbox()
    @StateObject private var appLock = AppLock()
    @AppStorage("appearance") private var appearance = "system"
    @AppStorage(ScenePrivacyCover.preference) private var privacyCover = false
    @State private var firstLaunch = true
    @State private var previous: ChatDirectory?
    @State private var incoming: Chat?

    // Keep views and drafts mounted, but don't open storage or restart relay
    // and queued shares until this foreground session is authenticated.
    private var workspacePhase: ScenePhase {
        phase == .active && appLock.locked ? .inactive : phase
    }

    var body: some View {
        NavigationStack(path: $nav.stack) {
            Group {
                if let directory = model.displayedDirectory {
                    HomeTabs(selection: $nav.tab) { tab in home(tab, directory) }
                        .id(directory.status.id)
                } else if let problem = model.problem {
                    VStack(spacing: 18) {
                        Image("KiteMark").resizable().scaledToFit().frame(width: 64)
                        Text(problem).multilineTextAlignment(.center)
                        Button("Try again") { model.perform(.open) }
                            .buttonStyle(PrimaryButtonStyle()).disabled(model.busy)
                    }.padding().frame(maxWidth: 420)
                } else {
                    ProgressView()
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity).background(Color.canvas.ignoresSafeArea())
            .toolbar(.hidden, for: .navigationBar)
            .navigationDestination(for: Route.self) { route in
                Group {
                    if let directory = model.displayedDirectory {
                        destination(route, directory)
                    } else {
                        ProgressView()
                    }
                }
                .navigationBarTitleDisplayMode(.inline)
                .toolbar(navigationBar(for: route), for: .navigationBar)
                .background(Color.canvas.ignoresSafeArea())
            }
        }
        .overlay(alignment: .top) {
            if model.showsActivity { ProgressView().padding(10).background(.regularMaterial, in: Capsule()) }
        }
        .overlay(alignment: .top) {
            if workspacePhase == .active, let incoming, !nav.stack.contains(.conversation(incoming.id)), let directory = model.directory,
               let chat = directory.chat(incoming.id), !chat.isDissolved, directory.membership(chat) != nil,
               chat.lastMessage?.id == incoming.lastMessage?.id {
                Button {
                    self.incoming = nil
                    nav.open(chat)
                } label: {
                    notice(chat, style: directory.status.preferences?.presentation ?? "private")
                }.buttonStyle(.plain).padding(.horizontal).frame(maxWidth: 460)
            }
        }
        .task(id: incoming) {
            guard incoming != nil else { return }
            do { try await Task.sleep(for: .seconds(4)); incoming = nil } catch {}
        }
        .onChange(of: model.displayedDirectory?.status.id) { _ in
            // On failure, expose the retry screen instead of leaving a detail
            // route waiting for a directory. Routes also belong to one identity.
            nav.stack = []
            nav.pairing = false
        }
        .onChange(of: model.directory) { directory in
            if let directory { nav.reconcile(with: directory) }
            defer { previous = directory }
            guard workspacePhase == .active, let previous, let directory, previous.status.id == directory.status.id else { incoming = nil; return }
            if let incoming, directory.chat(incoming.id).flatMap(directory.membership) == nil { self.incoming = nil }
            if let chat = directory.chats.first(where: { chat in
                guard !chat.isDissolved, directory.membership(chat) != nil, let last = chat.lastMessage, last.author != chat.device,
                      let old = previous.chat(chat.id), old.grouped, old.incoming != true, old.device == chat.device, old.lastMessage?.id != last.id,
                      (old.lastMessage?.timeMs ?? 0) <= last.timeMs else { return false }
                return !nav.stack.contains(.conversation(chat.id))
            }) { incoming = chat }
        }
        .onChange(of: nav.stack) { stack in
            if let incoming, stack.contains(.conversation(incoming.id)) { self.incoming = nil }
        }
        .operationAlert(model)
        .sheet(isPresented: $nav.pairing) { PairingView() }
        .environmentObject(model).environmentObject(nav).environmentObject(appLock)
        .allowsHitTesting(!appLock.locked)
        .accessibilityHidden(appLock.locked)
        .background(ScenePrivacyCover(mode: privacyCover ? .scene : .off, appearance: appearance, appLock: appLock))
        .tint(.controlInk)
        .preferredColorScheme(appearance == "system" ? nil : appearance == "dark" ? .dark : .light)
        .task(id: workspacePhase == .active ? model.directory?.shareSnapshot : nil) {
            guard workspacePhase == .active, model.directory != nil else { return }
            await inbox.watch(model: model)
        }
        .onChange(of: appLock.enabled, initial: true) { _, enabled in
            ShareSuggestions.protectChats(enabled)
        }
        .onChange(of: workspacePhase, initial: true) { _, phase in observe(phase) }
    }

    private func navigationBar(for route: Route) -> Visibility {
        if #available(iOS 26, *), case .conversation(let id) = route,
           model.displayedDirectory?.chat(id) != nil { return .hidden }
        return .visible
    }

    private func notice(_ chat: Chat, style: String) -> some View {
        HStack {
            Image("KiteMark").resizable().scaledToFit().frame(width: 36)
            VStack(alignment: .leading, spacing: 4) {
                if style != "source" && style != "full" {
                    Text("New message").font(.headline)
                } else {
                    Text(verbatim: chat.title).font(.headline)
                    Text(verbatim: style == "full" ? chat.lastMessage?.summary ?? "" : chat.authorName ?? "")
                        .font(.subheadline).lineLimit(1)
                }
            }
            Spacer()
        }.padding(14).background(.regularMaterial, in: RoundedRectangle(cornerRadius: 18))
    }

    private func observe(_ phase: ScenePhase) {
        if phase != .active { incoming = nil }
        model.observe(phase)
        if phase == .active && firstLaunch {
            firstLaunch = false
            model.setRelay(UserDefaults.standard.bool(forKey: "clipboardRelay"))
            model.perform(.open)
        }
        if phase == .background { nav.pairing = false }
    }

    @ViewBuilder private func home(_ tab: MainTab, _ directory: ChatDirectory) -> some View {
        switch tab {
        case .messages: Conversations(inbox: inbox, directory: directory)
        case .devices: DevicesPage(directory: directory)
        case .settings: SettingsPage(directory: directory)
        }
    }

    @ViewBuilder private func destination(_ route: Route, _ directory: ChatDirectory) -> some View {
        switch route {
        case .conversation(let id):
            if let chat = directory.chat(id) { Conversation(chat: chat, directory: directory).id([chat.id, chat.device]) }
            else { Text("This chat is unavailable.") }
        case .history(let id):
            HistoryPage(directory: directory, scope: id)
        case .device(let id):
            if let peer = directory.status.devices.first(where: { $0.id == id && $0.active }) {
                DeviceDetail(peer: peer, directory: directory)
            } else { Text("This device is no longer paired.") }
        case .members(let id):
            if let chat = directory.chat(id) { MembersPage(chat: chat, directory: directory) }
        case .choose(let target): ChooseChat(directory: directory, target: target)
        case let .invite(id, target):
            if let id, let chat = directory.chat(id), !chat.primary, directory.canManage(chat) {
                ChatEditor(directory: directory, chat: chat, target: target)
            } else if id == nil && directory.canAddDevices {
                ChatEditor(directory: directory, chat: nil, target: target)
            } else { Text("This chat is unavailable.") }
        case .diagnostics: DiagnosticsView()
        case .about, .privacy: InfoPage(privacy: route == .privacy)
        }
    }
}

struct ChatIcon: View {
    static let symbols = [
        "home": "house", "briefcase": "briefcase", "school": "graduationcap", "chat": "bubble.left",
        "star": "star", "heart": "heart", "folder": "folder", "travel": "airplane", "camera": "camera",
        "game": "gamecontroller", "music": "music.note", "coffee": "cup.and.saucer", "book": "book", "rocket": "sparkles"
    ]
    let icon: String
    var size: CGFloat = 54

    var body: some View {
        Image(systemName: icon == "all" ? "macbook.and.iphone" : Self.symbols[icon] ?? "bubble.left")
            .font(.system(size: size * 0.42, weight: .medium)).foregroundStyle(icon == "all" ? Color.onControl : .controlInk)
            .frame(width: size, height: size)
            .background(icon == "all" ? Color.hop : .field, in: RoundedRectangle(cornerRadius: size * 0.31))
            .accessibilityHidden(true)
    }
}

extension Chat {
    var glyph: String { primary ? "all" : icon ?? "chat" }
}

private struct Conversations: View {
    @State private var removal: ChatRemoval?
    @ObservedObject var inbox: ShareInbox
    @EnvironmentObject private var model: SampleModel
    @EnvironmentObject private var nav: Navigation
    let directory: ChatDirectory

    var body: some View {
        PaddedPage {
            PageHeader(title: "Messages") {
                Menu {
                    Button { nav.stack.append(.invite(nil, nil)) } label: { Label("New Chat", systemImage: "square.and.pencil") }
                    Button { nav.stack.append(.choose(nil)) } label: { Label("Invite Devices", systemImage: "person.badge.plus") }
                    Button { nav.pairing = true } label: { Label("Add Device", systemImage: "plus") }
                } label: { PlusIcon(label: "New Chat or Invitation") }
                .accessibilityIdentifier("messages.add").disabled(!directory.canAddDevices)
            }
            NavigationLink(value: Route.history(nil)) {
                Label("Search chat history", systemImage: "magnifyingglass")
                    .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading).padding(.horizontal, 14)
                    .foregroundStyle(Color.muted).background(Color.field, in: RoundedRectangle(cornerRadius: 13))
            }.buttonStyle(.plain)
            ShareReview(inbox: inbox)
            ForEach(directory.chats) { chat in
                NavigationLink(value: Route.conversation(chat.id)) {
                    HStack(spacing: 14) {
                        ChatIcon(icon: chat.glyph)
                        VStack(alignment: .leading, spacing: 9) {
                            HStack {
                                Text(verbatim: chat.title).font(.headline).lineLimit(1)
                                if chat.primary {
                                    Image(systemName: "pin").font(.caption).foregroundStyle(Color.muted)
                                        .accessibilityLabel("Pinned")
                                }
                                Spacer()
                                if let date = chat.lastMessage?.date {
                                    Text(date.formatted(date: Calendar.current.isDateInToday(date) ? .omitted : .numeric,
                                                        time: Calendar.current.isDateInToday(date) ? .shortened : .omitted))
                                        .font(.caption).foregroundStyle(Color.muted)
                                }
                            }
                            summary(chat).font(.subheadline).foregroundStyle(Color.muted).lineLimit(1)
                        }
                    }.frame(minHeight: 73).contentShape(Rectangle())
                        .overlay(alignment: .bottom) { Rectangle().fill(Color.primary.opacity(0.1)).frame(height: 0.5).padding(.leading, 68).offset(y: 8) }
                }.buttonStyle(.plain)
                    .contextMenu {
                        ChatRemovalButtons(chat: chat, directory: directory, removal: $removal)
                    }
            }
            if !directory.primary.grouped && directory.canAddDevices {
                Text("Send messages, photos and files between your own devices.")
                    .font(.subheadline).foregroundStyle(Color.muted)
                Button { nav.pairing = true } label: { Label("Add Device", systemImage: "plus.circle") }
                    .buttonStyle(SecondaryButtonStyle()).padding(.top, 14)
            }
        }.confirmChatRemoval($removal)
    }

    @ViewBuilder private func summary(_ chat: Chat) -> some View {
        if chat.grouped && chat.incoming != true && !directory.visibleChat(chat) {
            Text("This chat is unavailable.")
        } else if chat.isDissolved {
            Label("Dissolved · Read only on this device", systemImage: "lock")
        } else if let draft = model.drafts[chat.id], !draft.isEmpty {
            HStack(spacing: 4) { Text("Draft").foregroundStyle(Color.hop); Text(verbatim: draft) }
        } else if let message = chat.lastMessage {
            HStack(spacing: 4) {
                if message.author != chat.device, let author = chat.authorName { Text(verbatim: author + " · ") }
                if message.file != nil { Image(systemName: "paperclip") }
                Text(verbatim: message.summary)
            }
        } else if chat.incoming == true {
            Text("Joining chat…")
        } else if chat.pending {
            Text("Check pairing result")
        } else if let pending = chat.pendingDevices, !pending.isEmpty {
            Text("Invitation pending")
        } else if chat.primary {
            Text("Share with all paired devices")
        } else { Text("No messages yet.") }
    }
}
