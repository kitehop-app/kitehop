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
    @Published private(set) var status: Snapshot?
    @Published private(set) var nearby: [String] = []
    @Published private(set) var discoveryFailed = false
    @Published private(set) var peerError = false
    @Published private(set) var busy = false
    @Published private(set) var problem: LocalizedStringKey?
    @Published private(set) var sentID: String?
    @Published private(set) var check: ReopenCheck?
    @Published var address = ""
    @Published var draft = ""

    private let store: any SampleStore
    private let work = DeviceWork()
    private var polling: Task<Void, Never>?
    private let bonjour = Bonjour()
    private var revision = 0
    private var foreground = false
    private var started = false

    init(store: any SampleStore = DeviceStore()) {
        self.store = store
        bonjour.changed = { [weak self] addresses, failed in
            guard let self else { return }
            if self.nearby != addresses { self.nearby = addresses }
            if self.discoveryFailed != failed { self.discoveryFailed = failed }
        }
    }

    var deviceName: String { UIDevice.current.userInterfaceIdiom == .pad ? "iPad" : "iPhone" }
    var target: String { address.trimmingCharacters(in: .whitespacesAndNewlines) }

    deinit { polling?.cancel() }

    private func clearSession(resume: Bool) {
        started = resume
        status = nil
        check = nil
        sentID = nil
        peerError = false
        bonjour.stop()
    }

    func observe(_ phase: ScenePhase) {
        polling?.cancel()
        polling = nil
        foreground = phase == .active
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
                if peerError != update.peerError { peerError = update.peerError }
            } catch {
                guard revision == expected else { return }
                problem = "Could not read the local database. Reopen it to retry."
                clearSession(resume: false)
                try? await store.close()
            }
        }.value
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
            started = true
            restart = true
            check = nil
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
                status = update.snapshot
                if let id = update.sentID {
                    sentID = id
                    draft = ""
                }
                if restart {
                    check = update.check
                    peerError = update.peerError
                    scan()
                }
            } catch {
                guard revision == expected else { return }
                switch error as? DeviceStore.Failure {
                case .address:
                    problem = "Check the computer address and port."
                case .stale:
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
