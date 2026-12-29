import SwiftUI

struct ChooseChat: View {
    let directory: ChatDirectory
    let target: String?

    var body: some View {
        PaddedPage {
            Text("Which chat?").font(.title.bold()).padding(.vertical)
            ForEach(directory.invitationChoices(for: target)) { chat in
                NavigationLink(value: Route.invite(chat.id, target)) {
                    HStack(spacing: 14) {
                        ChatIcon(icon: chat.glyph)
                        VStack(alignment: .leading, spacing: 6) {
                            Text(verbatim: chat.title).font(.headline)
                            Text(verbatim: directory.members(chat).map(\.title).joined(separator: " · "))
                                .font(.footnote).foregroundStyle(Color.muted).lineLimit(1)
                        }
                        Spacer()
                        MoreIndicator()
                    }.frame(minHeight: 70).contentShape(Rectangle())
                }.buttonStyle(.plain)
            }
            NavigationLink(value: Route.invite(nil, target)) {
                Label("New Chat", systemImage: "plus.circle")
            }.buttonStyle(SecondaryButtonStyle()).disabled(!directory.canAddDevices)
        }.navigationTitle("Invite Devices")
    }
}

struct InvitationSelection {
    var ids: Set<String> = []
    var confirmation = false
    private var requested: Set<String> = []
    var matchesRequest: Bool { !ids.isEmpty && requested == ids }

    mutating func ask() {
        requested = ids
        confirmation = true
    }

    init(target: String?, eligible: [Peer]) {
        if let target, eligible.contains(where: { $0.id == target }) { ids.insert(target) }
    }

    mutating func refresh(_ eligible: [String]) {
        let valid = ids.intersection(eligible)
        if valid != ids { confirmation = false }
        ids = valid
    }
}

struct ChatEditor: View {
    @Environment(\.scenePhase) private var phase
    @EnvironmentObject private var nav: Navigation
    @EnvironmentObject private var model: SampleModel
    let directory: ChatDirectory
    let chat: Chat?
    @State private var name = ""
    @State private var icon = "home"
    @State private var selection: InvitationSelection

    init(directory: ChatDirectory, chat: Chat?, target: String?) {
        self.directory = directory
        self.chat = chat
        _selection = State(initialValue: InvitationSelection(target: target, eligible: directory.eligible(for: chat)))
    }

    private var cleanName: String { name.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var eligible: [Peer] { directory.eligible(for: chat) }
    private var recipients: [Peer] { eligible.filter { selection.ids.contains($0.id) } }
    private var invalid: Bool {
        if !directory.canAddDevices || model.busy || recipients.count != selection.ids.count { return true }
        if let chat { return !directory.canManage(chat) || selection.ids.isEmpty }
        return cleanName.isEmpty || cleanName.utf8.count > 128 || cleanName.hasHiddenCharacters ||
            directory.chats.contains { $0.title.normalizedName == cleanName.normalizedName }
    }

    var body: some View {
        PaddedPage {
            if let chat {
                HStack(spacing: 12) { ChatIcon(icon: chat.glyph); Text(verbatim: chat.title).font(.title2.bold()) }
            } else {
                HStack(spacing: 12) {
                    ChatIcon(icon: icon)
                    TextField("Chat name", text: $name).autocorrectionDisabled()
                        .padding().background(Color.field, in: RoundedRectangle(cornerRadius: 16))
                }
                if !cleanName.isEmpty && (cleanName.utf8.count > 128 || cleanName.hasHiddenCharacters) {
                    Text("Use a shorter name without control characters.").font(.footnote).foregroundStyle(Color.hop)
                } else if directory.chats.contains(where: { $0.title.normalizedName == cleanName.normalizedName }) {
                    Text("A chat already has this name.").font(.footnote).foregroundStyle(Color.hop)
                }
                Panel(title: "Choose an icon") {
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 44))], spacing: 10) {
                        ForEach(ChatIcon.symbols.keys.sorted(), id: \.self) { key in
                            Button { icon = key } label: {
                                ChatIcon(icon: key, size: 43)
                                    .overlay(RoundedRectangle(cornerRadius: 14).stroke(icon == key ? Color.hop : .clear, lineWidth: 2))
                            }
                            .accessibilityLabel(Text(LocalizedStringKey("icon." + key)))
                            .accessibilityAddTraits(icon == key ? .isSelected : [])
                        }
                    }.padding(.vertical, 14)
                }
            }
            Panel(title: "Choose paired devices") {
                ForEach(eligible) { peer in
                    let included = selection.ids.contains(peer.id)
                    Button {
                        if included { selection.ids.remove(peer.id) } else { selection.ids.insert(peer.id) }
                    } label: {
                        DeviceRow(peer: peer, directory: directory, selected: included)
                    }.buttonStyle(.plain).accessibilityAddTraits(included ? .isSelected : [])
                    Divider().padding(.leading, 52)
                }
                Button { nav.pairing = true } label: {
                    HStack {
                        Label("Pair a new device", systemImage: "plus.circle"); Spacer(); MoreIndicator()
                    }.frame(minHeight: 58).contentShape(Rectangle())
                }.buttonStyle(.plain).disabled(!directory.canAddDevices)
            }
            if recipients.contains(where: { !$0.online }) {
                Text("Offline devices will be invited when they reconnect.")
                    .font(.footnote).foregroundStyle(Color.muted)
            }
            if !selection.ids.isEmpty {
                Text("Invited devices can read this chat’s messages, photos and files, including its history.")
                    .font(.footnote).foregroundStyle(Color.muted)
            }
        }
        .navigationTitle(chat == nil ? LocalizedStringKey("New Chat") : "Invite Devices")
        .safeAreaInset(edge: .bottom) {
            Button(chat == nil ? LocalizedStringKey("Create Chat") : "Invite Devices") {
                if selection.ids.isEmpty { save() } else { selection.ask() }
            }.buttonStyle(PrimaryButtonStyle()).disabled(invalid)
                .padding().frame(maxWidth: 760)
        }
        .onChange(of: eligible.map(\.id)) { ids in selection.refresh(ids) }
        .onChange(of: phase) { if $0 != .active { selection.confirmation = false } }
        .confirmationDialog("Confirm invitation", isPresented: $selection.confirmation, titleVisibility: .visible) {
            Button("Invite") { if selection.matchesRequest { save() } }.disabled(invalid)
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("Give \(recipients.map(\.title).joined(separator: ", ")) access to all messages, photos and files in “\(chat?.title ?? cleanName)”?")
        }
    }

    private func save() {
        guard !invalid, phase == .active else { return }
        let input = ChatInput(name: chat == nil ? cleanName : nil, icon: chat == nil ? icon : nil,
                              devices: recipients.map(\.id))
        let path = chat.map { $0.path + "/invite" } ?? "/chats"
        model.submit(.api(path, input), returning: Chat.self) { result in nav.open(result) }
    }
}
