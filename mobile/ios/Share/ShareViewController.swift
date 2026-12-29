import Intents
import SwiftUI

final class ShareViewController: UIViewController {
    override func viewDidLoad() {
        super.viewDidLoad()
        guard let context = extensionContext else { return }
        let host = UIHostingController(rootView: ShareView(context: context))
        addChild(host)
        host.view.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(host.view)
        NSLayoutConstraint.activate([
            host.view.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            host.view.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            host.view.topAnchor.constraint(equalTo: view.topAnchor),
            host.view.bottomAnchor.constraint(equalTo: view.bottomAnchor)
        ])
        host.didMove(toParent: self)
    }
}

private struct ShareView: View {
    let context: NSExtensionContext
    @State private var targets: [ShareTarget] = []
    @State private var selection: ShareTarget?
    @State private var error: LocalizedStringKey?
    @State private var saving = false
    @State private var saved = false
    @ScaledMetric private var iconSize = 43.0

    private var input: NSItemProvider? {
        let items = context.inputItems.compactMap { $0 as? NSExtensionItem }
        let providers = items.flatMap { $0.attachments ?? [] }
        guard providers.count == 1 else { return nil }
        return providers.first
    }

    var body: some View {
        NavigationStack {
            Group {
                if saved {
                    VStack(spacing: 16) {
                        Image("KiteMark").resizable().scaledToFit().frame(width: 66).accessibilityHidden(true)
                        Text("Saved for KiteHop").font(.title2.bold())
                        Text("Open KiteHop to send.").foregroundStyle(.secondary)
                    }.multilineTextAlignment(.center).padding()
                } else {
                    List {
                        if let error {
                            Section { Label(error, systemImage: "exclamationmark.triangle").foregroundStyle(.secondary) }
                        }
                        if !targets.isEmpty {
                            Section {
                                ForEach(targets) { target in
                                    Button { selection = target; error = nil } label: {
                                        HStack(spacing: 12) {
                                            Image(systemName: target.symbol).font(.title3)
                                                .frame(width: iconSize, height: iconSize)
                                                .foregroundStyle(Color.controlInk)
                                                .background(Color.field, in: RoundedRectangle(cornerRadius: 13))
                                            VStack(alignment: .leading, spacing: 4) {
                                                Text(verbatim: target.title).font(.headline)
                                                Group {
                                                    if target.count == 1 { Text("1 device") }
                                                    else { Text("\(target.count) devices") }
                                                }.font(.footnote).foregroundStyle(.secondary)
                                            }
                                            Spacer()
                                            if selection == target {
                                                Image(systemName: "checkmark.circle.fill").foregroundStyle(Color.hop)
                                            }
                                        }.contentShape(Rectangle())
                                    }.buttonStyle(.plain).accessibilityAddTraits(selection == target ? .isSelected : [])
                                }
                            } header: { Text("Choose a chat") } footer: {
                                Text("KiteHop will send this item the next time you open the app. If the chat’s members change, it won’t be sent.")
                            }
                        }
                    }.scrollContentBackground(.hidden).disabled(saving)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Color.canvas.ignoresSafeArea())
            .navigationTitle("KiteHop").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .principal) {
                    Image("KiteWordmark").resizable().scaledToFit().frame(maxWidth: 105, maxHeight: 28)
                        .accessibilityLabel("KiteHop")
                }
                if !saved {
                    ToolbarItem(placement: .cancellationAction) {
                        Button { context.cancelRequest(withError: CocoaError(.userCancelled)) } label: {
                            Label("Cancel", systemImage: "xmark")
                        }.disabled(saving)
                    }
                }
                ToolbarItem(placement: .navigationBarTrailing) {
                    if saved {
                        Button("Done") { context.completeRequest(returningItems: []) }
                    } else if saving {
                        ProgressView()
                    } else {
                        Button("Send", action: send).disabled(selection == nil)
                    }
                }
            }.interactiveDismissDisabled(saving)
        }
        .tint(.controlInk)
        .onAppear {
            guard let input, ShareImport.item(input) != nil else {
                error = "Choose a single file, picture, link or text selection."
                return
            }
            targets = (try? ShareQueue.current().targets()) ?? []
            guard !targets.isEmpty else {
                error = "Open KiteHop and connect a device, then share again."
                return
            }
            if let intent = context.intent as? INSendMessageIntent {
                selection = targets.first { $0.id == intent.conversationIdentifier }
                if selection == nil { error = "This chat has changed. Choose a chat to continue." }
            }
        }
    }

    private func send() {
        guard !saving, !saved, let input, let item = ShareImport.item(input), let selection else { return }
        saving = true
        Task {
            defer { saving = false }
            do {
                try await ShareImport.stage(item, from: input, in: ShareQueue.current(), for: selection)
                saved = true
            } catch ShareQueue.Failure.targetChanged {
                self.selection = nil
                targets = (try? ShareQueue.current().targets()) ?? []
                self.error = targets.isEmpty
                    ? "Open KiteHop and connect a device, then share again."
                    : "This chat has changed. Choose a chat to continue."
            } catch {
                self.error = "Couldn’t save this item. Check storage and try again."
            }
        }
    }
}
