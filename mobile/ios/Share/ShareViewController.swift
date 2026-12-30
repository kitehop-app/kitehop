import Intents
import SwiftUI

final class ShareViewController: UIViewController {
    private let appLock = AppLock()
    private var content: UIView?
    private var gate: UIView?
    private var active = false
    private var visible = false

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = UIColor(Color.canvas)
        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(inactive), name: .NSExtensionHostWillResignActive, object: nil)
        center.addObserver(self, selector: #selector(backgrounded), name: .NSExtensionHostDidEnterBackground, object: nil)
        center.addObserver(self, selector: #selector(activated), name: .NSExtensionHostDidBecomeActive, object: nil)

        appLock.onLockChange = { [weak self] in self?.displayAccess() }
        displayAccess()
    }

    // Don't construct the chat picker or read its index before approval.
    private func displayAccess() {
        guard let context = extensionContext else { return }
        if appLock.locked && gate == nil {
            gate = attach(AppLockScreen(lock: appLock, onCancel: { [weak self] in
                self?.endPresentation()
                context.cancelRequest(withError: CocoaError(.userCancelled))
            }))
        }
        if !appLock.locked && content == nil {
            content = attach(ShareView(context: context, appLock: appLock))
        }
        gate?.isHidden = !appLock.locked
        content?.isHidden = appLock.locked || (appLock.enabled && !active)
    }

    private func attach<Content: View>(_ screen: Content) -> UIView {
        let host = UIHostingController(rootView: screen)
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
        return host.view
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        visible = true
        activated()
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        // A cancelled pull-down must leave the unlocked picker intact.
        // Only abort an outstanding prompt early on a committed dismissal.
        if appLock.locked, transitionCoordinator?.isInteractive != true,
           isBeingDismissed || isMovingFromParent { endPresentation() }
    }

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        if presentedViewController == nil { endPresentation() }
    }

    private func endPresentation() {
        visible = false
        backgrounded()
    }

    @objc private func activated() {
        guard visible else { return }
        active = true
        appLock.observe(.active)
        displayAccess()
    }

    @objc private func inactive() {
        active = false
        appLock.observe(.inactive)
        if appLock.enabled { content?.isHidden = true }
    }

    @objc private func backgrounded() {
        active = false
        appLock.observe(.background)
    }
}

private struct ShareView: View {
    let context: NSExtensionContext
    @ObservedObject var appLock: AppLock
    @AppStorage(AppLock.preference, store: UserDefaults(suiteName: ShareQueue.group)) private var required = false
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
        .onChange(of: required) { appLock.refreshPreference() }
        .onChange(of: appLock.locked, initial: true) { _, locked in
            selection = nil
            targets = []
            error = nil
            if !locked && !saved && !saving { loadTargets() }
        }
    }

    private func loadTargets() {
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

    private func send() {
        appLock.refreshPreference()
        guard !appLock.locked, !saving, !saved, let input, let item = ShareImport.item(input), let selection else { return }
        saving = true
        Task {
            defer { saving = false }
            do {
                try await ShareImport.stage(item, from: input, in: ShareQueue.current(), for: selection)
                saved = true
            } catch ShareQueue.Failure.targetChanged {
                guard !appLock.locked else { return }
                self.selection = nil
                targets = (try? ShareQueue.current().targets()) ?? []
                self.error = targets.isEmpty
                    ? "Open KiteHop and connect a device, then share again."
                    : "This chat has changed. Choose a chat to continue."
            } catch {
                guard !appLock.locked else { return }
                // A lock during staging cleared the picker while saving.
                if targets.isEmpty { loadTargets() }
                self.error = "Couldn’t save this item. Check storage and try again."
            }
        }
    }
}
