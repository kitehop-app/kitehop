import SwiftUI

struct ZoomPreview: UIViewRepresentable {
    let image: UIImage
    let name: String
    let toggleTools: () -> Void
    let close: () -> Void

    func makeUIView(context: Context) -> ImageViewport {
        let view = ImageViewport(image: image)
        view.photo.accessibilityLabel = name
        return view
    }

    func updateUIView(_ view: ImageViewport, context: Context) {
        view.toggleTools = toggleTools
        view.close = close
    }
}

// All anchor points are in unscaled image coordinates, independent of the
// safe area and of the size of the enclosing iPad window.
struct PhotoLayout {
    let image: CGSize
    let window: CGSize
    let fit: CGFloat
    let detail: CGFloat
    let maximum: CGFloat

    init?(image: CGSize, window: CGSize) {
        guard [image.width, image.height, window.width, window.height].allSatisfy({ $0.isFinite && $0 > 0 }) else {
            return nil
        }
        self.image = image
        self.window = window
        let width = window.width / image.width
        fit = min(width, window.height / image.height, 1)
        maximum = max(2, fit * 8, min(width, 8))
        // On tall screenshots the first zoom should make the text as wide
        // as the window. On an ordinary photo zoom into the tapped detail.
        detail = min(maximum, width > fit * 1.3 ? width : fit * 2.5)
    }

    func offset(center: CGPoint, scale: CGFloat) -> CGPoint {
        func axis(_ point: CGFloat, _ viewport: CGFloat, _ length: CGFloat) -> CGFloat {
            let limit = length * scale - viewport
            return limit <= 0 ? limit / 2 : min(limit, max(0, point * scale - viewport / 2))
        }
        return CGPoint(x: axis(center.x, window.width, image.width), y: axis(center.y, window.height, image.height))
    }

    func resizedScale(from previous: PhotoLayout, scale: CGFloat) -> CGFloat {
        guard scale > previous.fit * 1.01 else { return fit }
        // Keep a page-width screenshot readable when the device turns.
        if abs(scale * image.width - previous.window.width) < 1, window.width / image.width > fit * 1.01 {
            return min(maximum, window.width / image.width)
        }
        return min(maximum, fit * scale / previous.fit)
    }
}

final class ImageViewport: UIScrollView, UIScrollViewDelegate {
    let photo: UIImageView
    var toggleTools: (() -> Void)?
    var close: (() -> Void)?
    private var layout: PhotoLayout?
    private var focus: CGPoint
    private var resizing = false
    private let swipe = UISwipeGestureRecognizer()

    init(image: UIImage) {
        photo = UIImageView(image: image)
        focus = CGPoint(x: image.size.width / 2, y: image.size.height / 2)
        super.init(frame: .zero)
        photo.frame = CGRect(origin: .zero, size: image.size)
        addSubview(photo)
        contentSize = image.size
        delegate = self
        contentInsetAdjustmentBehavior = .never
        showsVerticalScrollIndicator = false
        showsHorizontalScrollIndicator = false
        let single = UITapGestureRecognizer(target: self, action: #selector(singleTap))
        let double = UITapGestureRecognizer(target: self, action: #selector(doubleTap))
        double.numberOfTapsRequired = 2
        single.require(toFail: double)
        addGestureRecognizer(single)
        addGestureRecognizer(double)
        swipe.direction = .down
        swipe.addTarget(self, action: #selector(closePhoto))
        addGestureRecognizer(swipe)
        panGestureRecognizer.require(toFail: swipe)
        photo.isAccessibilityElement = true
        photo.accessibilityIdentifier = "reader.image"
        photo.accessibilityTraits = .image
        photo.accessibilityCustomActions = [
            UIAccessibilityCustomAction(name: String(localized: "Zoom in")) { [weak self] _ in
                guard let self else { return false }
                zoomIn(at: focus, animated: false)
                return true
            },
            UIAccessibilityCustomAction(name: String(localized: "Fit image")) { [weak self] _ in
                guard let self else { return false }
                setZoomScale(minimumZoomScale, animated: false)
                return true
            }
        ]
    }

    required init?(coder: NSCoder) { nil }
    func viewForZooming(in scrollView: UIScrollView) -> UIView? { photo }
    func scrollViewDidZoom(_ scrollView: UIScrollView) {
        centerPhoto()
        rememberPosition()
    }
    func scrollViewDidScroll(_ scrollView: UIScrollView) { rememberPosition() }

    private func rememberPosition() {
        guard !resizing, layout?.window == bounds.size, zoomScale > 0 else { return }
        focus = CGPoint(x: bounds.midX / zoomScale, y: bounds.midY / zoomScale)
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        guard !resizing, layout?.window != bounds.size,
              let next = PhotoLayout(image: photo.bounds.size, window: bounds.size) else { return }
        resizing = true
        let target = layout.map { next.resizedScale(from: $0, scale: zoomScale) } ?? next.fit
        layout = next
        maximumZoomScale = next.maximum
        minimumZoomScale = next.fit
        setZoomScale(target, animated: false)
        centerPhoto()
        contentOffset = next.offset(center: focus, scale: zoomScale)
        resizing = false
        rememberPosition()
    }

    private func centerPhoto() {
        let x = max(0, (bounds.width - photo.frame.width) / 2)
        let y = max(0, (bounds.height - photo.frame.height) / 2)
        let inset = UIEdgeInsets(top: y, left: x, bottom: y, right: x)
        if inset != contentInset { contentInset = inset }
    }

    override func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        if gestureRecognizer === swipe { return zoomScale <= minimumZoomScale * 1.01 && !isZooming }
        return super.gestureRecognizerShouldBegin(gestureRecognizer)
    }

    // The close button is removed in full-screen reading mode. Keep
    // Escape available on the photo itself, including on iPad keyboards.
    override var canBecomeFirstResponder: Bool { true }
    override var keyCommands: [UIKeyCommand]? {
        (super.keyCommands ?? []) + [
            UIKeyCommand(input: UIKeyCommand.inputEscape, modifierFlags: [], action: #selector(closePhoto))
        ]
    }
    @objc private func singleTap() {
        becomeFirstResponder()
        toggleTools?()
    }
    @objc private func closePhoto() { close?() }

    @objc private func doubleTap(_ tap: UITapGestureRecognizer) {
        let animated = !UIAccessibility.isReduceMotionEnabled
        if zoomScale > minimumZoomScale * 1.01 {
            setZoomScale(minimumZoomScale, animated: animated)
        } else {
            zoomIn(at: tap.location(in: photo), animated: animated)
        }
    }

    func zoomIn(at point: CGPoint, animated: Bool) {
        guard let layout else { return }
        let scale = zoomScale <= layout.fit * 1.01 ? layout.detail : min(layout.maximum, zoomScale * 2)
        let offset = layout.offset(center: point, scale: scale)
        zoom(to: CGRect(x: offset.x / scale, y: offset.y / scale,
                        width: bounds.width / scale, height: bounds.height / scale), animated: animated)
    }
}
