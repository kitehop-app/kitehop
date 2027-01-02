import SwiftUI

@MainActor
private final class CloseTime {
    private var task = UIBackgroundTaskIdentifier.invalid

    init() {
        task = UIApplication.shared.beginBackgroundTask(withName: "Close KiteHop database") { [weak self] in
            self?.end()
        }
    }

    func end() {
        guard task != .invalid else { return }
        let current = task
        task = .invalid
        UIApplication.shared.endBackgroundTask(current)
    }
}

@MainActor
final class SampleModel: ObservableObject {
    @Published private(set) var status: Snapshot? {
        didSet { updateRelay() }
    }
    // Keep the existing view hierarchy during suspension. Only an open store
    // supplies a live directory for operations, relay and incoming notices.
    @Published private(set) var displayedDirectory: ChatDirectory? {
        didSet {
            updateRelay()
            guard let current = displayedDirectory else { return }
            for id in Set(drafts.keys).union(attachments.keys) {
                if let chat = current.chat(id), !chat.isDissolved,
                   (chat.primary ? current.status : current.otherStatus[id])?.removed != true,
                   oldValue == nil || oldValue?.chat(id)?.device == chat.device { continue }
                drafts[id] = nil
                attachments[id] = nil
            }
        }
    }
    var directory: ChatDirectory? { status == nil ? nil : displayedDirectory }
    var showsActivity: Bool { busy && status != nil }
    private(set) var historySession = 0
    @Published var importing = Set<String>()
    @Published var attachments: [String: [Attachment]] = [:]
    @Published var drafts: [String: String] = [:]
    @Published var actionError: LocalizedStringKey?
    @Published private(set) var nearby: [String] = []
    @Published private(set) var discoveryFailed = false
    @Published private(set) var peerError = false
    @Published private(set) var busy = false
    @Published private(set) var problem: LocalizedStringKey?
    @Published private(set) var sentID: String?
    @Published private(set) var check: ReopenCheck?
    @Published var draft = ""

    private let store: any SampleStore
    private let relay: ClipboardRelay
    private let relayPreferences: UserDefaults
    @Published private(set) var relayEnabled = false
    private let work = DeviceWork()
    private var polling: Task<Void, Never>?
    private let bonjour = Bonjour()
    // Every write advances this before awaiting work, even if busy resets in the same frame.
    @Published private(set) var revision = 0
    @Published private(set) var readSession = 0
    private var draftOwner: String?
    @Published private(set) var foreground = false
    private var started = false

    init(store: any SampleStore = DeviceStore(), board: (any RelayBoard)? = nil,
         relayPreferences: UserDefaults = .standard) {
        self.store = store
        relay = ClipboardRelay(board: board ?? SystemBoard())
        self.relayPreferences = relayPreferences
        bonjour.changed = { [weak self] addresses, failed in
            guard let self else { return }
            if self.nearby != addresses { self.nearby = addresses }
            if self.discoveryFailed != failed { self.discoveryFailed = failed }
        }
    }

    var deviceName: String { UIDevice.current.userInterfaceIdiom == .pad ? "iPad" : "iPhone" }

    deinit { polling?.cancel() }

    private func clearSession(resume: Bool) {
        started = resume
        status = nil
        if !resume { displayedDirectory = nil }
        check = nil
        sentID = nil
        peerError = false
        bonjour.stop()
    }

    func observe(_ phase: ScenePhase) {
        polling?.cancel()
        polling = nil
        foreground = phase == .active
        if !foreground { readSession += 1 }
        updateRelay()
        if phase == .background {
            let time = CloseTime()
            revision += 1
            busy = false
            clearSession(resume: started)
            work.enqueue { [store] in
                defer { time.end() }
                try? await store.close()
            }
            return
        }
        guard foreground else { return }
        if started && status == nil { perform(.open) }
        polling = Task { [weak self] in
            while !Task.isCancelled {
                await self?.refresh()
                do { try await Task.sleep(for: .milliseconds(600)) }
                catch { return }
            }
        }
    }

    private func refresh() async {
        guard !busy && status != nil else { return }
        let expected = revision
        await work.enqueue { [self] in
            guard foreground, revision == expected else { return }
            do {
                bonjour.refresh()
                let update = try await store.poll(peers: nearby)
                guard foreground, revision == expected else { return }
                if update.snapshot != status { status = update.snapshot }
                if let next = update.directory?.usingLocalModel(deviceName), next != directory { displayedDirectory = next }
                if peerError != update.peerError { peerError = update.peerError }
            } catch is CancellationError {
                return
            } catch {
                guard foreground, revision == expected else { return }
                problem = "Could not read the local database. Reopen it to retry."
                clearSession(resume: false)
                try? await store.close()
            }
        }.value
    }

    func setRelay(_ enabled: Bool) {
        relayEnabled = enabled
        relayPreferences.set(enabled, forKey: "clipboardRelay")
        updateRelay()
    }

    func requestPasteAccess() -> PasteRequestResult {
        guard foreground, relayEnabled else { return .unavailable }
        return relay.requestPasteAccess()
    }

    private func updateRelay() {
        let enabled = foreground && relayEnabled && status?.grouped == true &&
            status?.id == directory?.status.id && directory?.status.removed == false
        relay.update(id: enabled ? status?.id : nil, using: store) { [weak self] in
            self?.setRelay(false)
            self?.actionError = "Clipboard Relay stopped. Check permissions and try again."
        }
    }

    func scan() {
        if let status { bonjour.start(port: status.port) }
    }

    func perform(_ action: DeviceStore.Action) {
        guard foreground, !busy else { return }
        busy = true
        problem = nil
        revision += 1
        let expected = revision
        let restart: Bool
        switch action {
        case .open, .reopen:
            readSession += 1
            started = true
            restart = true
            check = nil
            relay.update(id: nil, using: store) {}
            bonjour.stop()
        default:
            restart = false
        }
        work.enqueue { [self] in
            guard revision == expected else { return }
            defer { if revision == expected { busy = false } }
            do {
                let update = try await store.run(action, peers: nearby)
                guard revision == expected else { return }
                if restart {
                    if displayedDirectory != nil, update.directory?.status.id != update.snapshot.id {
                        throw DeviceStore.Failure.storage
                    }
                    if let draftOwner, draftOwner != update.snapshot.id {
                        drafts.removeAll()
                        attachments.removeAll()
                        draft = ""
                    }
                    draftOwner = update.snapshot.id
                    // Message revisions belong to one lifetime of the service.
                    historySession += 1
                }
                if let next = update.directory { displayedDirectory = next.usingLocalModel(deviceName) }
                status = update.snapshot
                if let id = update.sentID {
                    sentID = id
                    draft = ""
                }
                if case .nearby = action { peerError = update.peerError }
                if restart {
                    check = update.check
                    peerError = update.peerError
                    scan()
                }
            } catch {
                guard revision == expected else { return }
                defer {
                    if status != nil { actionError = problem }
                }
                switch error as? DeviceStore.Failure {
                case .address where !restart:
                    problem = "Check the computer address and port."
                case .staleMessage where status != nil:
                    // Verification failed before the current store was closed.
                    updateRelay()
                    problem = "This message is no longer available. Choose another."
                    scan()
                default:
                    if restart {
                        clearSession(resume: false)
                        problem = "Could not open the database. Unlock this device and try again."
                        try? await store.close()
                    } else {
                        problem = "The operation failed. Check the connection and try again."
                    }
                }
            }
        }
    }
}

extension SampleModel {
    func read<T: Decodable & Sendable>(_ type: T.Type, at path: String) async throws -> T {
        let result = try await data(.api(path))
        return try JSONDecoder.mobile().decode(T.self, from: result)
    }

    func data(_ request: DeviceRequest) async throws -> Data {
        guard foreground, status != nil else { throw CancellationError() }
        let expected = readSession
        let response = try await store.exchange(request)
        try Task.checkCancellation()
        guard foreground, readSession == expected else { throw CancellationError() }
        return response
    }

    func sendFiles(in chat: Chat, caption: String) {
        guard foreground, !busy, !importing.contains(chat.id), let files = attachments[chat.id], !files.isEmpty else { return }
        busy = true
        revision += 1
        let expected = revision
        work.enqueue { [self] in
            defer { if revision == expected { busy = false } }
            for (index, file) in files.enumerated() {
                guard foreground, revision == expected, let directory, let current = directory.chat(chat.id),
                      current.device == chat.device, directory.canManage(current),
                      attachments[chat.id]?.first === file else { return }
                do {
                    _ = try await store.exchange(.sendFile(chat: chat.id, file: file.url, caption: index == 0 ? caption : ""))
                    guard attachments[chat.id]?.first === file else { return }
                    attachments[chat.id]?.removeFirst()
                    if attachments[chat.id]?.isEmpty == true { attachments[chat.id] = nil }
                    if index == 0, drafts[chat.id] == caption { drafts[chat.id] = nil }
                    if index == 0, let target = directory.shareTarget(for: current) { ShareSuggestions.sent(target) }
                } catch {
                    if revision == expected { actionError = "Upload stopped. Check your messages before sending again." }
                    break
                }
            }
            if revision == expected, let updated = try? await store.poll(peers: nearby), revision == expected {
                status = updated.snapshot
                if let next = updated.directory { displayedDirectory = next.usingLocalModel(deviceName) }
            }
        }
    }

    func submit<T: Decodable & Sendable>(_ request: DeviceRequest, returning type: T.Type,
                                         then complete: @escaping (T) -> Void) {
        guard foreground, !busy, status != nil else { return }
        busy = true
        revision += 1
        let expected = revision
        work.enqueue { [self] in
            guard revision == expected else { return }
            defer { if revision == expected { busy = false } }
            do {
                let response = try await store.exchange(request)
                let value = try JSONDecoder.mobile().decode(T.self, from: response)
                guard revision == expected else { return }
                // Once the write succeeds, a later refresh failure must not encourage a duplicate send.
                if let updated = try? await store.poll(peers: nearby), revision == expected {
                    status = updated.snapshot
                    if let next = updated.directory { displayedDirectory = next.usingLocalModel(deviceName) }
                }
                guard revision == expected else { return }
                complete(value)
            } catch {
                if revision == expected {
                    actionError = "The operation failed. Check the connection and try again."
                }
            }
        }
    }
}
