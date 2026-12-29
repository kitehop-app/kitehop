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

    func makeUIView(context: Context) -> Observer { Observer() }
    func updateUIView(_ view: Observer, context: Context) { view.mode = mode }
    static func dismantleUIView(_ view: Observer, coordinator: ()) { view.detach() }

    final class Observer: UIView {
        private(set) var cover: UIWindow?
        private var inactive = false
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
    static let background = UIColor(red: 1, green: 190 / 255, blue: 77 / 255, alpha: 1)
    private let rabbit = UIImageView(image: UIImage(named: "Rabbit")?.withRenderingMode(.alwaysTemplate))
    private let wordmark = UIImageView(image: UIImage(named: "Wordmark")?.withRenderingMode(.alwaysTemplate))

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = Self.background
        tintColor = UIColor(red: 39 / 255, green: 33 / 255, blue: 34 / 255, alpha: 1)
        tintAdjustmentMode = .normal
        isAccessibilityElement = true
        accessibilityLabel = "KiteHop"
        for image in [rabbit, wordmark] {
            image.contentMode = .scaleAspectFit
            addSubview(image)
        }
    }

    required init?(coder: NSCoder) { nil }

    override func layoutSubviews() {
        super.layoutSubviews()
        // The stacked mark uses a 404 × 344 artboard. The rabbit asset has
        // transparent padding, so align its artwork, not its bounding box.
        let scale = min(0.72, bounds.width * 0.54 / 404, bounds.height * 0.55 / 344)
        rabbit.frame = CGRect(x: bounds.midX - 109.5 * scale, y: bounds.midY - 178 * scale,
                              width: 221 * scale, height: 221 * scale)
        wordmark.frame = CGRect(x: bounds.midX - 189 * scale, y: bounds.midY + 62 * scale,
                                width: 378 * scale, height: 102 * scale)
    }
}
