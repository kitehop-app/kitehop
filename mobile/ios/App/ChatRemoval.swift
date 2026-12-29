import SwiftUI

struct ChatRemoval {
    enum Action: String {
        case leave, dissolve, delete

        var title: LocalizedStringKey {
            switch self {
            case .leave: return "Leave and Delete"
            case .dissolve: return "Dissolve Chat"
            case .delete: return "Delete Local History"
            }
        }

        var icon: String {
            switch self {
            case .leave: return "rectangle.portrait.and.arrow.right"
            case .dissolve: return "person.2.slash"
            case .delete: return "trash"
            }
        }

        var explanation: LocalizedStringKey {
            switch self {
            case .leave:
                return "Remove this device from the chat and delete its local history and files. The chat stays open on other devices."
            case .dissolve:
                return "End this chat for everyone. Each device keeps its own messages and saved files as read-only history. This can’t be undone."
            case .delete:
                return "Delete this read-only history and its files from this device only. This can’t be undone."
            }
        }
    }

    struct Result: Decodable, Sendable {
        let cleanup: Bool?
    }

    let chat: Chat
    let action: Action

    func request(in directory: ChatDirectory) -> DeviceRequest? {
        guard let current = directory.chat(chat.id), current.device == chat.device, current.title == chat.title,
              directory.removals(for: current).contains(action) else { return nil }
        return .api(current.path + (action == .dissolve ? "/dissolve" : "/leave"), ChatInput(device: current.device))
    }
}

extension ChatDirectory {
    func removals(for chat: Chat) -> [ChatRemoval.Action] {
        guard !chat.primary, membership(chat) != nil, !chat.pending else { return [] }
        if chat.isDissolved { return [.delete] }
        return chat.canDissolve == true ? [.leave, .dissolve] : [.leave]
    }
}

struct ChatRemovalButtons: View {
    let chat: Chat
    let directory: ChatDirectory
    @Binding var removal: ChatRemoval?
    var inPanel = false

    var body: some View {
        ForEach(directory.removals(for: chat), id: \.self) { action in
            Button(role: .destructive) {
                removal = ChatRemoval(chat: chat, action: action)
            } label: {
                let label = Label(action.title, systemImage: action.icon)
                if inPanel {
                    label.labelStyle(PanelLabelStyle.device).foregroundStyle(.red)
                        .frame(maxWidth: .infinity, alignment: .leading).panelRow()
                } else { label }
            }
        }
    }
}

private struct ConfirmChatRemoval: ViewModifier {
    @Environment(\.scenePhase) private var phase
    @EnvironmentObject private var model: SampleModel
    @Binding var removal: ChatRemoval?

    func body(content: Content) -> some View {
        content.confirmationDialog(Text(verbatim: removal?.chat.title ?? ""),
                                   isPresented: Binding(get: { removal != nil }, set: { if !$0 { removal = nil } }),
                                   titleVisibility: .visible, presenting: removal) { removal in
            Button(removal.action.title, role: .destructive) {
                guard phase == .active, let directory = model.directory,
                      let request = removal.request(in: directory) else { return }
                model.submit(request, returning: ChatRemoval.Result.self) { result in
                    model.drafts[removal.chat.id] = nil
                    if result.cleanup == true {
                        model.actionError = "Chat removed. Local file cleanup is still pending."
                    }
                }
            }.disabled(model.busy)
            Button("Cancel", role: .cancel) {}
        } message: { removal in
            Text(removal.action.explanation)
        }
        .onChange(of: phase) { if $0 != .active { removal = nil } }
        .onChange(of: model.directory) { directory in
            if let removal, directory.flatMap(removal.request) == nil { self.removal = nil }
        }
    }
}

extension View {
    func confirmChatRemoval(_ removal: Binding<ChatRemoval?>) -> some View {
        modifier(ConfirmChatRemoval(removal: removal))
    }
}
