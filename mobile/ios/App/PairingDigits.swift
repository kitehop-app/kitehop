import SwiftUI

// Keep paste, deletion, hardware keys and accessibility in one native editor.
struct PairingDigits: UIViewRepresentable {
    @Binding var text: String
    @Environment(\.isEnabled) private var enabled
    @Environment(\.redactionReasons) private var redaction

    func makeUIView(context: Context) -> CodeField { CodeField(frame: .zero) }

    func updateUIView(_ field: CodeField, context: Context) {
        field.onEdit = { text = $0 }
        field.redacted = redaction.contains(.privacy)
        field.isEnabled = enabled && !field.redacted
        field.accessibilityElementsHidden = field.redacted
        field.isAccessibilityElement = !field.redacted
        if field.text != text { field.text = text }
        field.setNeedsLayout()
    }
}

final class CodeField: UITextField, UITextFieldDelegate {
    var onEdit: ((String) -> Void)?
    var redacted = false { didSet { setNeedsLayout() } }
    private let slots = UIStackView()

    override init(frame: CGRect) {
        super.init(frame: frame)
        keyboardType = .numberPad
        accessibilityLabel = String(localized: "Six digits")
        autocorrectionType = .no
        spellCheckingType = .no
        textColor = .clear
        tintColor = UIColor(Color.hop)
        semanticContentAttribute = .forceLeftToRight
        delegate = self
        slots.isUserInteractionEnabled = false
        slots.accessibilityElementsHidden = true
        slots.semanticContentAttribute = .forceLeftToRight
        slots.distribution = .fillEqually
        slots.spacing = 8
        for _ in 0..<6 {
            let label = UILabel()
            label.font = .monospacedDigitSystemFont(ofSize: 28, weight: .semibold)
            label.textAlignment = .center
            label.textColor = .label
            label.layer.cornerRadius = 12
            label.layer.masksToBounds = true
            label.adjustsFontSizeToFitWidth = true
            slots.addArrangedSubview(label)
        }
        insertSubview(slots, at: 0)
        addTarget(self, action: #selector(changed), for: .editingChanged)
        addTarget(self, action: #selector(redraw), for: [.editingDidBegin, .editingDidEnd])
    }

    required init?(coder: NSCoder) { nil }
    override var intrinsicContentSize: CGSize { CGSize(width: UIView.noIntrinsicMetric, height: 60) }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window != nil && isEnabled { becomeFirstResponder() }
    }

    override func traitCollectionDidChange(_ previousTraitCollection: UITraitCollection?) {
        super.traitCollectionDidChange(previousTraitCollection)
        setNeedsLayout()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        slots.frame = bounds
        let value = Array(redacted ? "" : text ?? "")
        let cursor = selectedTextRange.map { offset(from: beginningOfDocument, to: $0.start) }
        for (index, view) in slots.arrangedSubviews.enumerated() {
            let active = !redacted && isFirstResponder && cursor == index
            (view as? UILabel)?.text = index < value.count ? String(value[index]) : ""
            view.backgroundColor = UIColor(Color.field)
            view.layer.borderColor = UIColor(Color.hop).resolvedColor(with: traitCollection).cgColor
            view.layer.borderWidth = active ? 2 : 0
        }
    }

    override func closestPosition(to point: CGPoint) -> UITextPosition? {
        let step = (bounds.width + slots.spacing) / 6
        let index = Int(max(0, min(6, ((point.x + slots.spacing / 2) / step).rounded())))
        return position(from: beginningOfDocument, offset: min(index, text?.count ?? 0))
    }

    override func caretRect(for position: UITextPosition) -> CGRect {
        let index = offset(from: beginningOfDocument, to: position)
        guard !redacted, (0...6).contains(index) else { return .zero }
        if index == 6 { return CGRect(x: bounds.maxX - 5, y: bounds.midY - 13, width: 2, height: 26) }
        let step = (bounds.width + slots.spacing) / 6
        let x = CGFloat(index) * step + (index < (text?.count ?? 0) ? 5 : (step - slots.spacing) / 2)
        return CGRect(x: x - 1, y: bounds.midY - 13, width: 2, height: 26)
    }

    func textFieldDidChangeSelection(_ textField: UITextField) { setNeedsLayout() }
    @objc private func redraw() { setNeedsLayout() }

    @objc private func changed() {
        guard markedTextRange == nil else { return }
        let digits = String((text ?? "").filter { $0.isASCII && $0.isNumber }.prefix(6))
        if text != digits { text = digits }
        onEdit?(digits)
        setNeedsLayout()
    }

    func textField(_ field: UITextField, shouldChangeCharactersIn range: NSRange, replacementString input: String) -> Bool {
        let digits = input.filter { !$0.isWhitespace && $0 != "-" }
        guard digits.allSatisfy({ $0.isASCII && $0.isNumber }) else { return false }
        if digits.count == 6 {
            text = digits
            changed()
            return false
        }
        return digits == input && (text?.utf16.count ?? 0) - range.length + digits.count <= 6
    }
}
