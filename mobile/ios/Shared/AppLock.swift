import LocalAuthentication
import SwiftUI

enum UnlockMethod {
    case faceID, touchID, passcode

    var title: LocalizedStringKey {
        switch self {
        case .faceID: "Require Face ID"
        case .touchID: "Require Touch ID"
        case .passcode: "Require Device Passcode"
        }
    }

    var symbol: String {
        switch self {
        case .faceID: "faceid"
        case .touchID: "touchid"
        case .passcode: "lock"
        }
    }
}

@MainActor
protocol OwnerAuthentication: AnyObject {
    var method: UnlockMethod { get }
    func authenticate(reason: String) async throws
    func invalidate()
}

@MainActor
private final class DeviceOwner: OwnerAuthentication {
    private let context = LAContext()

    var method: UnlockMethod {
        guard context.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: nil) else { return .passcode }
        switch context.biometryType {
        case .faceID: return .faceID
        case .touchID: return .touchID
        default: return .passcode
        }
    }

    func authenticate(reason: String) async throws {
        guard try await context.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason) else {
            throw CancellationError()
        }
    }

    func invalidate() { context.invalidate() }
}

// Only the preference is shared. Each presentation of the share extension
// and each foreground session of the app must earn its own unlock.
@MainActor
final class AppLock: ObservableObject {
    static let preference = "appLockEnabled"
    private let defaults: UserDefaults?
    private let makeContext: @MainActor () -> any OwnerAuthentication
    private var context: (any OwnerAuthentication)?
    private var active = false
    private var automatic = true
    private enum Request { case unlock, change(Bool) }
    private enum Verification {
        case idle, evaluating, approved(Request)
    }
    @Published private var verification: Verification = .idle

    @Published private(set) var enabled: Bool
    // An extension may synchronously mount its picker in this callback.
    // Unlike $locked (willSet), the picker must see the committed value.
    var onLockChange: (() -> Void)?
    @Published private(set) var locked: Bool {
        didSet { onLockChange?() }
    }
    var checking: Bool {
        if case .evaluating = verification { return true }
        return false
    }
    var awaitingActivation: Bool {
        if case .approved = verification { return true }
        return false
    }
    @Published private(set) var failure: LocalizedStringKey?

    init(defaults: UserDefaults? = UserDefaults(suiteName: ShareQueue.group),
         makeContext: @escaping @MainActor () -> any OwnerAuthentication = { DeviceOwner() }) {
        self.defaults = defaults
        self.makeContext = makeContext
        let required = defaults?.bool(forKey: Self.preference) ?? true
        enabled = required
        locked = required
    }

    var method: UnlockMethod { makeContext().method }

    func observe(_ phase: ScenePhase) {
        active = phase == .active
        if phase == .background {
            // Invalidate before any late reply can touch the new session.
            cancel()
            automatic = true
            if enabled { locked = true }
        } else if active {
            refreshPreference()
            if case let .approved(request) = verification { accept(request) }
            if locked && automatic { unlock() }
        }
    }

    func refreshPreference() {
        let required = defaults?.bool(forKey: Self.preference) ?? true
        guard enabled != required else { return }
        cancel()
        enabled = required
        locked = required
        automatic = true
        if active && required { unlock() }
    }

    func setEnabled(_ enabled: Bool) {
        guard !locked, enabled != self.enabled else { return }
        authenticate(.change(enabled))
    }

    func unlock() {
        guard locked else { return }
        authenticate(.unlock)
    }

    private func cancel() {
        let old = context
        context = nil
        old?.invalidate()
        verification = .idle
        failure = nil
    }

    private func authenticate(_ request: Request) {
        guard active, case .idle = verification else { return }
        automatic = false
        verification = .evaluating
        failure = nil
        let next = makeContext()
        context = next
        let reason: String
        switch request {
        case .unlock: reason = String(localized: "Unlock KiteHop to access your chats.")
        case .change: reason = String(localized: "Verify your identity to change the KiteHop lock.")
        }
        Task { [weak self] in
            guard self?.context === next else { return }
            do {
                try await next.authenticate(reason: reason)
                guard let self, self.context === next else { return }
                self.context = nil
                // The system prompt itself may temporarily deactivate the app.
                if self.active { self.accept(request) }
                else { self.verification = .approved(request) }
            } catch {
                guard let self, self.context === next else { return }
                self.context = nil
                self.verification = .idle
                self.failure = (error as? LAError)?.code == .passcodeNotSet
                    ? "Set a device passcode in Settings, then try again."
                    : "Couldn’t verify your identity. Try again."
            }
        }
    }

    private func accept(_ request: Request) {
        verification = .idle
        switch request {
        case .unlock:
            locked = false
        case .change(let value):
            defaults?.set(value, forKey: Self.preference)
            enabled = value
        }
    }
}

struct AppLockScreen: View {
    @ObservedObject var lock: AppLock
    var onCancel: (() -> Void)?

    var body: some View {
        ZStack {
            Color.canvas.ignoresSafeArea()
            ViewThatFits(in: .vertical) {
                prompt
                ScrollView { prompt.frame(maxWidth: .infinity) }
            }
            .padding(.top, onCancel == nil ? 0 : 56)
        }
        .overlay(alignment: .topLeading) {
            if let onCancel {
                Button(action: onCancel) {
                    Label("Cancel", systemImage: "xmark").labelStyle(.iconOnly).frame(width: 44, height: 44)
                }
                .accessibilityIdentifier("appLock.cancel")
                .tint(.controlInk).padding(12)
            }
        }
        .foregroundStyle(Color.controlInk)
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isModal)
    }

    private var prompt: some View {
        VStack(spacing: 20) {
            Image("KiteWordmark").resizable().scaledToFit().frame(maxWidth: 184).accessibilityHidden(true)
            if lock.awaitingActivation {
                // Authentication is complete. Keep the opaque cover until
                // this scene can receive input, without a second spinner.
                Image(systemName: "checkmark.circle.fill").font(.title2)
                    .accessibilityLabel("Done").accessibilityIdentifier("appLock.approved")
            } else if lock.checking {
                ProgressView().accessibilityLabel("Verifying…").accessibilityIdentifier("appLock.progress")
            } else {
                Text("KiteHop is locked").font(.title2.bold()).accessibilityAddTraits(.isHeader)
                if let failure = lock.failure {
                    Text(failure).font(.callout).foregroundStyle(Color.muted)
                        .accessibilityIdentifier("appLock.failure")
                }
                Button(action: lock.unlock) {
                    Label("Unlock", systemImage: "lock.open").font(.headline)
                        .padding(.horizontal, 25).frame(minHeight: 48)
                        .foregroundStyle(Color.onControl).background(Color.controlInk, in: Capsule())
                }.buttonStyle(.plain).accessibilityIdentifier("appLock.unlock")
            }
        }.multilineTextAlignment(.center).padding(24)
    }
}
