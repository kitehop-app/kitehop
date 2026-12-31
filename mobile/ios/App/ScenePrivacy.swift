import Combine
import SwiftUI

extension View {
    func protectPairingDigits() -> some View { modifier(PairingPrivacy()) }
}

private struct PairingPrivacy: ViewModifier {
    @Environment(\.scenePhase) private var phase

    func body(content: Content) -> some View {
        content.privacySensitive()
            .redacted(reason: phase == .active ? [] : .privacy)
            .accessibilityHidden(phase != .active)
            // A snapshot can precede the next SwiftUI layout pass.
            .overlay { ScenePrivacyCover(mode: .digits).allowsHitTesting(false) }
    }
}

// UIKit presents previews, alerts and sheets outside the SwiftUI root. A
// non-key window masks snapshots. The interactive lock takes the key window
// only for the time it needs to protect the entire scene.
struct ScenePrivacyCover: UIViewRepresentable {
    static let preference = "privacyCover"
    enum Mode { case off, scene, digits }
    let mode: Mode
    var appearance = "system"
    var appLock: AppLock?

    func makeUIView(context: Context) -> Observer { Observer() }
    func updateUIView(_ view: Observer, context: Context) {
        view.appearance = appearance == "dark" ? .dark : appearance == "light" ? .light : .unspecified
        view.mode = mode
        view.appLock = appLock
    }
    static func dismantleUIView(_ view: Observer, coordinator: ()) { view.detach() }

    final class Observer: UIView {
        private(set) var cover: UIWindow?
        private weak var observedScene: UIWindowScene?
        private var inactive = false
        private var locked = false
        private var subscription: AnyCancellable?
        private weak var protectedWindow: UIWindow?
        private var previousAccessibility = false
        private var previousInteraction = true
        var appLock: AppLock? {
            didSet {
                guard oldValue !== appLock else { return }
                oldValue?.observe(.inactive)
                subscription = appLock?.$locked.sink { [weak self] value in
                    self?.locked = value
                    self?.refresh()
                }
                if appLock == nil { locked = false; refresh() }
                syncIfAttached()
            }
        }
        var appearance: UIUserInterfaceStyle = .unspecified {
            didSet { if appearance != oldValue { cover?.overrideUserInterfaceStyle = appearance } }
        }
        var mode: Mode = .off {
            didSet { if mode != oldValue { refresh() } }
        }

        override func didMoveToWindow() {
            detach()
            guard let scene = window?.windowScene else { return }
            observedScene = scene
            let center = NotificationCenter.default
            center.addObserver(self, selector: #selector(hideContent), name: UIScene.willDeactivateNotification, object: scene)
            center.addObserver(self, selector: #selector(backgrounded), name: UIScene.didEnterBackgroundNotification, object: scene)
            center.addObserver(self, selector: #selector(showContent), name: UIScene.didActivateNotification, object: scene)
            inactive = scene.activationState != .foregroundActive
            refresh()
            syncIfAttached()
        }

        // The scene is the lock's only lifecycle source. Either the view or
        // the lock may be attached after didActivate. Leave the SwiftUI view
        // update before publishing, and never replay a captured phase.
        private func syncIfAttached() {
            guard let appLock, let scene = observedScene else { return }
            DispatchQueue.main.async { [weak self, weak scene, weak appLock] in
                guard let self, let scene, let appLock, self.appLock === appLock,
                      self.observedScene === scene, self.window?.windowScene === scene else { return }
                switch scene.activationState {
                case .foregroundActive where !self.inactive: appLock.observe(.active)
                case .background where self.inactive: appLock.observe(.background)
                default: break
                }
            }
        }

        func detach() {
            NotificationCenter.default.removeObserver(self)
            observedScene = nil
            appLock?.observe(.inactive)
            inactive = false
            dismissCover()
        }

        @objc func backgrounded() {
            inactive = true
            appLock?.observe(.background)
            refresh()
        }

        @objc func hideContent() {
            inactive = true
            appLock?.observe(.inactive)
            refresh()
        }

        @objc func showContent() {
            inactive = false
            // Commit any pending approval in the scene's activation callback.
            // SwiftUI can deliver its scenePhase update a render pass later.
            appLock?.observe(.active)
            refresh()
        }

        private func dismissCover() {
            let restoreKey = cover?.isKeyWindow == true
            cover?.isHidden = true
            cover = nil
            if let host = protectedWindow {
                protectedWindow = nil
                host.accessibilityElementsHidden = previousAccessibility
                host.isUserInteractionEnabled = previousInteraction
                if restoreKey && !host.isHidden { host.makeKey() }
            }
        }

        private func refresh() {
            backgroundColor = inactive && mode == .digits ? UIColor(Color.canvas) : .clear
            guard let host = window, let scene = observedScene, host.windowScene === scene else { return }
            if locked, let appLock {
                guard protectedWindow == nil else { return }
                let mask = cover
                protectedWindow = host
                previousAccessibility = host.accessibilityElementsHidden
                previousInteraction = host.isUserInteractionEnabled
                host.endEditing(true)
                host.accessibilityElementsHidden = true
                host.isUserInteractionEnabled = false
                let gate = UIWindow(windowScene: scene)
                gate.windowLevel = .alert + 2
                gate.overrideUserInterfaceStyle = appearance
                gate.backgroundColor = PrivacyBrand.background
                gate.accessibilityViewIsModal = true
                gate.rootViewController = UIHostingController(rootView: AppLockScreen(lock: appLock))
                cover = gate
                gate.makeKeyAndVisible()
                gate.layoutIfNeeded()
                mask?.isHidden = true
                return
            }
            guard inactive, mode == .scene || appLock?.enabled == true else {
                dismissCover()
                return
            }
            if protectedWindow != nil { dismissCover() }
            guard cover == nil else { return }
            let curtain = PrivacyWindow(windowScene: scene)
            curtain.overrideUserInterfaceStyle = appearance
            curtain.windowLevel = .alert + 1
            curtain.isUserInteractionEnabled = false
            curtain.accessibilityViewIsModal = true
            curtain.backgroundColor = PrivacyBrand.background
            let controller = UIViewController()
            controller.view = PrivacyBrand()
            curtain.rootViewController = controller
            cover = curtain
            curtain.isHidden = false
            curtain.layoutIfNeeded()
        }
    }
}

private final class PrivacyWindow: UIWindow {
    override var canBecomeKey: Bool { false }
}

private final class PrivacyBrand: UIView {
    static let background = UIColor(named: "KiteCanvas") ?? .systemBackground
    private let mark = UIImageView(image: UIImage(named: "KiteMark"))
    private let name = UIView()
    private let wordmark = UIImageView(image: UIImage(named: "KiteWordmark"))

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = Self.background
        isAccessibilityElement = true
        accessibilityLabel = "KiteHop"
        mark.contentMode = .scaleAspectFit
        name.clipsToBounds = true
        addSubview(mark)
        name.addSubview(wordmark)
        addSubview(name)
    }

    required init?(coder: NSCoder) { nil }

    override func layoutSubviews() {
        super.layoutSubviews()
        // The supplied horizontal lockup includes the kite on its left.
        // Show only the lettering below the separate mark in this layout.
        let artwork = CGSize(width: 498.6, height: 124)
        let letters = CGRect(x: 110, y: 22, width: artwork.width - 110, height: artwork.height - 22)
        let width = min(236, bounds.width * 0.48, bounds.height * 0.65)
        let scale = width / letters.width
        let side = width * 0.56
        let gap = width * 0.075
        let height = letters.height * scale
        let top = bounds.midY - (side + gap + height) / 2
        mark.frame = CGRect(x: bounds.midX - side / 2, y: top, width: side, height: side)
        name.frame = CGRect(x: bounds.midX - width / 2, y: mark.frame.maxY + gap, width: width, height: height)
        wordmark.frame = CGRect(x: -letters.minX * scale, y: -letters.minY * scale,
                                width: artwork.width * scale, height: artwork.height * scale)
    }
}
