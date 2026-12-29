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
// single non-key window covers the scene. Pairing digits always get a local mask.
struct ScenePrivacyCover: UIViewRepresentable {
    static let preference = "privacyCover"
    enum Mode { case off, scene, digits }
    let mode: Mode
    var appearance = "system"

    func makeUIView(context: Context) -> Observer { Observer() }
    func updateUIView(_ view: Observer, context: Context) {
        view.appearance = appearance == "dark" ? .dark : appearance == "light" ? .light : .unspecified
        view.mode = mode
    }
    static func dismantleUIView(_ view: Observer, coordinator: ()) { view.detach() }

    final class Observer: UIView {
        private(set) var cover: UIWindow?
        private var inactive = false
        var appearance: UIUserInterfaceStyle = .unspecified {
            didSet { if appearance != oldValue { cover?.overrideUserInterfaceStyle = appearance } }
        }
        var mode: Mode = .off {
            didSet { if mode != oldValue { refresh() } }
        }

        override func didMoveToWindow() {
            detach()
            guard let scene = window?.windowScene else { return }
            let center = NotificationCenter.default
            center.addObserver(self, selector: #selector(hideContent), name: UIScene.willDeactivateNotification, object: scene)
            center.addObserver(self, selector: #selector(hideContent), name: UIScene.didEnterBackgroundNotification, object: scene)
            center.addObserver(self, selector: #selector(showContent), name: UIScene.didActivateNotification, object: scene)
            if scene.activationState != .foregroundActive { hideContent() }
        }

        func detach() {
            NotificationCenter.default.removeObserver(self)
            showContent()
        }

        @objc func hideContent() {
            inactive = true
            refresh()
        }

        @objc func showContent() {
            inactive = false
            refresh()
        }

        private func refresh() {
            backgroundColor = inactive && mode == .digits ? UIColor(Color.canvas) : .clear
            guard inactive, mode == .scene, let scene = window?.windowScene else {
                cover?.isHidden = true
                cover = nil
                return
            }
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
