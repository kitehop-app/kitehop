import SwiftUI

extension Peer {
    var symbol: String {
        let value = original.lowercased()
        if value.contains("ipad") || value.contains("tablet") || value.contains("平板") { return "ipad" }
        if value.contains("book") || value.contains("laptop") { return "laptopcomputer" }
        if value.contains("phone") || value.contains("android") || value.contains("手机") { return "iphone" }
        return "desktopcomputer"
    }

    func problem(with text: String, among peers: [Peer]) -> LocalizedStringKey? {
        if text.isEmpty { return "Enter a device name." }
        if text.unicodeScalars.count > 24 { return "Use up to 24 characters." }
        if text.hasHiddenCharacters { return "Remove invisible control characters." }
        let duplicate = peers.contains {
            $0.id != id && $0.active && $0.title.normalizedName == text.normalizedName
        }
        return duplicate ? "Another device already has this name." : nil
    }
}

extension String {
    var normalizedName: String {
        trimmingCharacters(in: .whitespacesAndNewlines).precomposedStringWithCompatibilityMapping.lowercased()
    }
    var hasHiddenCharacters: Bool {
        unicodeScalars.contains {
            $0.properties.isBidiControl || $0.properties.generalCategory == .control || $0 == "\u{200b}" || $0 == "\u{feff}"
        }
    }
}

struct DeviceRow: View {
    let peer: Peer
    let directory: ChatDirectory
    var selected: Bool?
    var linkable = true
    var local: Bool { peer.id == directory.status.id }

    var body: some View {
        HStack(spacing: PanelLabelStyle.device.spacing) {
            Image(systemName: peer.symbol).font(.title3).dynamicTypeSize(...DynamicTypeSize.xxxLarge)
                .frame(width: PanelLabelStyle.device.iconWidth, height: PanelLabelStyle.device.iconWidth)
                .background(Color.field, in: RoundedRectangle(cornerRadius: 13))
                .overlay(alignment: .bottomTrailing) {
                    if !local {
                        Circle().fill(peer.online ? Color.hop : .muted).frame(width: 9, height: 9)
                            .overlay(Circle().stroke(Color.panel, lineWidth: 2))
                    }
                }
            VStack(alignment: .leading, spacing: 6) {
                Text(verbatim: peer.title).font(.headline)
                if local { Text("This device").font(.footnote).foregroundStyle(Color.muted) }
                else if linkable {
                    Text(verbatim: directory.roomNames(peer.id)).font(.footnote).foregroundStyle(Color.muted).lineLimit(2)
                }
            }
            Spacer(minLength: 0)
            if !local {
                Text(peer.online ? LocalizedStringKey("Connected") : "Offline")
                    .font(.caption).foregroundStyle(peer.online ? Color.hop : .muted)
            }
            if let selected {
                Image(systemName: selected ? "checkmark.circle.fill" : "circle")
                    .foregroundStyle(selected ? Color.hop : .muted).font(.title3)
            } else if linkable { MoreIndicator() }
        }.frame(minHeight: 74).contentShape(Rectangle())
    }
}

private struct DeviceList: View {
    let title: LocalizedStringKey
    let peers: [Peer]
    let directory: ChatDirectory

    var body: some View {
        Panel(title: title) {
            ForEach(peers) { peer in
                if peer.id != peers.first?.id { Divider().padding(.leading, PanelLabelStyle.device.textInset) }
                if directory.status.devices.contains(where: { $0.id == peer.id && $0.active }) {
                    NavigationLink(value: Route.device(peer.id)) { DeviceRow(peer: peer, directory: directory) }
                        .buttonStyle(.plain)
                } else {
                    DeviceRow(peer: peer, directory: directory, linkable: false)
                }
            }
        }
    }
}

struct DevicesPage: View {
    @EnvironmentObject private var nav: Navigation
    let directory: ChatDirectory

    var body: some View {
        PaddedPage {
            PageHeader(title: "Devices") {
                Button { nav.pairing = true } label: { PlusIcon(label: "Add Device") }
                    .accessibilityIdentifier("devices.add").disabled(!directory.canAddDevices)
            }
            if directory.primary.grouped && directory.canAddDevices {
                RestoreInbox(directory: directory).id([directory.primary.device, directory.primary.path])
            }
            if let local = directory.local {
                DeviceList(title: "This device", peers: [local], directory: directory)
            }
            if !directory.canAddDevices {
                Text("This device is no longer paired.")
            } else if directory.paired.isEmpty {
                Button { nav.pairing = true } label: {
                    Label("Pair another device", systemImage: "plus.circle")
                }.buttonStyle(SecondaryButtonStyle())
            } else {
                DeviceList(title: "Paired", peers: directory.paired, directory: directory)
            }
        }
    }
}

struct MembersPage: View {
    @State private var removal: ChatRemoval?
    @EnvironmentObject private var nav: Navigation
    let chat: Chat
    let directory: ChatDirectory

    var body: some View {
        PaddedPage {
            if chat.primary {
                Text("New messages in All Devices go to every paired device. Invite devices separately to other chats.")
                    .foregroundStyle(Color.muted)
            }
            if directory.membership(chat) != nil {
                DeviceList(title: "Chat members", peers: directory.members(chat), directory: directory)
            } else { Text("This chat is unavailable.") }
            let pending = directory.paired.filter { chat.pendingDevices?.contains($0.id) == true }
            if directory.canManage(chat) && !pending.isEmpty {
                DeviceList(title: "Invitation pending", peers: pending, directory: directory)
            }
            if chat.isDissolved {
                Label("Dissolved · Read only on this device", systemImage: "lock").foregroundStyle(Color.muted)
            } else {
                Button(chat.primary ? LocalizedStringKey("Add Device") : "Invite Devices") {
                    if chat.primary { nav.pairing = true }
                    else { nav.stack.append(.invite(chat.id, nil)) }
                }.buttonStyle(PrimaryButtonStyle()).disabled(!directory.canManage(chat))
            }
            if !directory.removals(for: chat).isEmpty {
                Panel {
                    ChatRemovalButtons(chat: chat, directory: directory, removal: $removal, inPanel: true)
                }
            }
        }
        .navigationTitle(chat.title)
        .confirmChatRemoval($removal)
    }
}

struct DeviceDetail: View {
    let peer: Peer
    let directory: ChatDirectory
    @State private var rename = false

    var body: some View {
        PaddedPage {
            VStack(spacing: 12) {
                Image(systemName: peer.symbol).font(.largeTitle).frame(width: 78, height: 78)
                    .background(Color.field, in: RoundedRectangle(cornerRadius: 24))
                Text(verbatim: peer.title).font(.title2.bold())
                if let original = peer.originalName, original != peer.title {
                    Text("Original name: \(original)").foregroundStyle(Color.muted)
                }
            }.frame(maxWidth: .infinity).padding(.vertical, 20)
            Panel {
                Button { rename = true } label: {
                    PanelActionLabel(title: "Rename", icon: "pencil")
                        .labelStyle(PanelLabelStyle.device)
                }.buttonStyle(.plain)
            }
            Panel(title: "Chats") {
                ForEach(directory.rooms(for: peer.id)) { chat in
                    NavigationLink(value: Route.conversation(chat.id)) {
                        HStack(spacing: PanelLabelStyle.device.spacing) {
                            ChatIcon(icon: chat.glyph, size: PanelLabelStyle.device.iconWidth)
                            Text(verbatim: chat.title).font(.headline)
                            Spacer()
                            MoreIndicator()
                        }.frame(minHeight: 74).contentShape(Rectangle())
                    }.buttonStyle(.plain)
                }
            }
            if peer.id != directory.status.id && !directory.invitationChoices(for: peer.id).isEmpty {
                NavigationLink("Invite to a Chat", value: Route.choose(peer.id)).buttonStyle(PrimaryButtonStyle())
            }
        }.navigationTitle("Device Details")
            .sheet(isPresented: $rename) { RenameDevice(peer: peer, directory: directory) }
    }
}

private struct RenameDevice: View {
    @EnvironmentObject private var model: SampleModel
    @Environment(\.dismiss) private var dismiss
    let peer: Peer
    let directory: ChatDirectory
    @State private var text = ""
    @FocusState private var focused: Bool

    var body: some View {
        let name = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let reset = name == peer.original
        let problem = reset ? nil : peer.problem(with: name, among: directory.status.devices)
        NavigationStack {
            PaddedPage {
                Image(systemName: peer.symbol).font(.largeTitle).frame(maxWidth: .infinity).padding(.top, 30)
                Text("Original name: \(peer.original)").foregroundStyle(Color.muted).frame(maxWidth: .infinity)
                Text("Device name").font(.subheadline).foregroundStyle(Color.muted).padding(.top, 16)
                HStack {
                    TextField("Device name", text: $text).focused($focused).tint(.hop)
                        .textInputAutocapitalization(.never).autocorrectionDisabled()
                    if !text.isEmpty {
                        Button { text = "" } label: { Image(systemName: "xmark.circle.fill") }
                            .accessibilityLabel("Clear name")
                    }
                }.padding().background(Color.field, in: RoundedRectangle(cornerRadius: 14))
                HStack {
                    if let problem { Text(problem).foregroundStyle(.red) }
                    Spacer()
                    Text(verbatim: "\(name.unicodeScalars.count)/24")
                }.font(.footnote)
                Text("This name appears only on this device. Other devices keep their own names.")
                    .font(.subheadline).foregroundStyle(Color.muted)
                if !reset {
                    Button("Restore original name") { text = peer.original }.buttonStyle(SecondaryButtonStyle())
                }
            }
            .navigationTitle("Rename Device").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { SheetButton("Cancel", icon: "xmark") { dismiss() } }
                ToolbarItem(placement: .navigationBarTrailing) {
                    SheetButton("Save", icon: "checkmark") {
                        let input = ChatInput(name: reset ? "" : name, device: peer.id)
                        model.submit(.api(directory.primary.path + "/alias", input), returning: Receipt.self) { _ in dismiss() }
                    }.disabled(model.busy || problem != nil || name == peer.title)
                }
            }
            .onAppear { text = peer.title; focused = true }
        }.operationAlert(model)
    }
}
