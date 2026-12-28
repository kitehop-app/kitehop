import SwiftUI

extension View {
    func privateSurface() -> some View { modifier(PrivateSurface()) }
}

private struct PrivateSurface: ViewModifier {
    @Environment(\.scenePhase) private var phase
    func body(content: Content) -> some View {
        content.opacity(phase == .active ? 1 : 0).accessibilityHidden(phase != .active)
    }
}

// UIKit presents system previews, alerts and sheets outside the SwiftUI root.
// Cover the whole scene synchronously before UIKit takes a switcher snapshot.
struct ScenePrivacyCover: UIViewRepresentable {
    func makeUIView(context: Context) -> Observer { Observer() }
    func updateUIView(_ view: Observer, context: Context) {}
    static func dismantleUIView(_ view: Observer, coordinator: ()) { view.detach() }

    final class Observer: UIView {
        private(set) var cover: UIWindow?

        override func didMoveToWindow() {
            detach()
            guard let scene = window?.windowScene else { return }
            let center = NotificationCenter.default
            center.addObserver(self, selector: #selector(hideContent), name: UIScene.willDeactivateNotification, object: scene)
            center.addObserver(self, selector: #selector(showContent), name: UIScene.didActivateNotification, object: scene)
            if scene.activationState != .foregroundActive { hideContent() }
        }

        func detach() {
            NotificationCenter.default.removeObserver(self)
            showContent()
        }

        @objc func hideContent() {
            guard let scene = window?.windowScene, cover == nil else { return }
            let curtain = UIWindow(windowScene: scene)
            curtain.windowLevel = .alert + 1
            curtain.isUserInteractionEnabled = false
            curtain.rootViewController = UIViewController()
            curtain.rootViewController?.view.backgroundColor = .systemBackground
            curtain.isHidden = false
            cover = curtain
        }

        @objc func showContent() {
            cover?.isHidden = true
            cover = nil
        }
    }
}
