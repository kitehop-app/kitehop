import SwiftUI
import SwaTex
import SwaTexRender

// Reserve a scalar per formula so Markdown can't consume TeX punctuation.
// Code spans and fences restore the original source instead of typesetting it.
struct FormulaSource {
    struct Formula {
        let original: String
        let latex: String
        let display: Bool
    }
    let markdown: String
    let formulas: [Unicode.Scalar: Formula]

    init(_ text: String) {
        let bytes = Array(text.utf8)
        var values: [Unicode.Scalar: Formula] = [:]
        let reserved = Set(text.unicodeScalars.filter { (0xe000...0xf8ff).contains($0.value) })
        var nextMarker = 0xe000
        var result = ""
        var copied = 0
        var i = 0
        func digit(_ b: UInt8) -> Bool { (48...57).contains(b) }
        func identifier(_ b: UInt8) -> Bool {
            digit(b) || (65...90).contains(b) || (97...122).contains(b) || b == 95
        }
        // Skip a complete backtick span or fenced block before looking for
        // math. A shell '$' must never pair with one in a different block.
        func skipCode(at start: Int) -> Int {
            let mark = bytes[start]
            var after = start + 1
            while after < bytes.count && bytes[after] == mark { after += 1 }
            let length = after - start
            func lineStart(_ index: Int) -> Bool {
                var k = index
                while k > 0 && bytes[k - 1] == 32 && index - k < 3 { k -= 1 }
                return k == 0 || bytes[k - 1] == 10
            }
            let fence = length >= 3 && lineStart(start) &&
                (mark != 96 || !bytes[after...].prefix(while: { $0 != 10 }).contains(96))
            guard mark == 96 || fence else { return after }
            var j = after
            while j < bytes.count {
                if bytes[j] != mark { j += 1; continue }
                let first = j
                while j < bytes.count && bytes[j] == mark { j += 1 }
                if fence {
                    if j - first >= length && lineStart(first) {
                        var last = j
                        while last < bytes.count && [9, 13, 32].contains(bytes[last]) { last += 1 }
                        if last == bytes.count || bytes[last] == 10 { return last }
                    }
                } else if j - first == length { return j }
            }
            return fence ? bytes.count : after
        }
        while i + 1 < bytes.count && values.count < 48 {
            if bytes[i] == 96 || bytes[i] == 126 { i = skipCode(at: i); continue }
            let start = i
            let dollar = bytes[i] == 36
            let display: Bool
            let length: Int
            let end: UInt8
            if dollar {
                display = bytes[i + 1] == 36
                length = display ? 2 : 1
                end = 36
                if !display && bytes[i + 1] <= 32 { i += 1; continue }
            } else if bytes[i] == 92 {
                guard bytes[i + 1] == 40 || bytes[i + 1] == 91 else { i += 2; continue }
                display = bytes[i + 1] == 91
                length = 2
                end = bytes[i + 1] + (display ? 2 : 1)
            } else { i += 1; continue }
            let body = i + length
            var j = body
            while j < bytes.count && j - body <= 768 {
                if !display && bytes[j] == 10 { break }
                if bytes[j] == 96 || bytes[j...].starts(with: [126, 126, 126]) { break }
                if dollar && bytes[j] == 36 {
                    if !display || (j + 1 < bytes.count && bytes[j + 1] == 36) { break }
                }
                if bytes[j] == 92 {
                    if !dollar && j + 1 < bytes.count && bytes[j + 1] == end { break }
                    j += 2
                } else { j += 1 }
            }
            i = body
            guard j > body, j - body <= 768, j + length <= bytes.count,
                  bytes[j + length - 1] == end, dollar || bytes[j] == 92 else { continue }
            if dollar && !display {
                // A new price, variable or formula opener is not a closing dollar.
                // Limit the boundary to ASCII so "$x$后" remains valid.
                guard bytes[j - 1] > 32, j + 1 == bytes.count || !identifier(bytes[j + 1]),
                      !bytes[body..<j].allSatisfy({ digit($0) || $0 == 44 || $0 == 46 }) else { continue }
            }
            while nextMarker <= 0xf8ff, let value = UnicodeScalar(nextMarker), reserved.contains(value) {
                nextMarker += 1
            }
            guard nextMarker <= 0xf8ff, let marker = UnicodeScalar(nextMarker) else { break }
            nextMarker += 1
            let original = String(decoding: bytes[start..<(j + length)], as: UTF8.self)
            let latex = String(decoding: bytes[body..<j], as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            values[marker] = Formula(original: original, latex: latex, display: display)
            result += String(decoding: bytes[copied..<start], as: UTF8.self)
            result.unicodeScalars.append(marker)
            i = j + length
            copied = i
        }
        result += String(decoding: bytes[copied...], as: UTF8.self)
        markdown = result
        formulas = values
    }
}

final class EquationImage: NSTextAttachment {
    let source: String
    let symbol: String?

    init(source: String, image: UIImage, descent: CGFloat, list: DisplayList) {
        self.source = source
        self.symbol = Self.plainSymbol(in: list)
        super.init(data: nil, ofType: nil)
        self.image = image
        bounds = CGRect(x: 0, y: -descent, width: image.size.width, height: image.size.height)
        accessibilityLabel = symbol ?? source
    }

    // A styled alphabet may use an ordinary letter's code for a different
    // symbol. Keep only the source action for those fonts and for composites.
    private static func plainSymbol(in list: DisplayList) -> String? {
        guard list.items.count == 1,
              case .glyphPath(_, _, _, let font, let code, _) = list.items[0],
              font == FontId.mathItalic.rawValue || font == FontId.mainRegular.rawValue,
              let scalar = Unicode.Scalar(code) else { return nil }
        switch scalar.properties.generalCategory {
        case .uppercaseLetter, .lowercaseLetter, .mathSymbol: return String(scalar)
        default: return nil
        }
    }

    required init?(coder: NSCoder) { nil }

    override func attachmentBounds(for textContainer: NSTextContainer?, proposedLineFragment line: CGRect,
                                   glyphPosition position: CGPoint, characterIndex index: Int) -> CGRect {
        fitting(line)
    }

    override func attachmentBounds(for attributes: [NSAttributedString.Key: Any], location: any NSTextLocation,
                                   textContainer: NSTextContainer?, proposedLineFragment line: CGRect,
                                   position: CGPoint) -> CGRect {
        fitting(line)
    }

    private func fitting(_ line: CGRect) -> CGRect {
        let scale = min(1, max(1, line.width) / bounds.width)
        return bounds.applying(CGAffineTransform(scaleX: scale, y: scale))
    }
}

@MainActor
enum MessageRenderer {
    static let richLimit = 128 * 1024
    static func render(_ source: String, font: UIFont, color: UIColor, markdown: Bool,
                       reading: Bool = false) -> NSAttributedString {
        let paragraph = NSMutableParagraphStyle()
        paragraph.lineSpacing = reading ? 5 : 2
        paragraph.paragraphSpacing = reading ? 9 : 4
        let base: [NSAttributedString.Key: Any] = [.font: font, .foregroundColor: color, .paragraphStyle: paragraph]
        let plain = NSAttributedString(string: source, attributes: base)
        guard markdown, source.utf8.count <= richLimit else { return plain }
        let prepared = FormulaSource(source)
        guard let document = try? AttributedString(markdown: prepared.markdown, options: .init(
            interpretedSyntax: .full, failurePolicy: .returnPartiallyParsedIfPossible)) else { return plain }
        let result = NSMutableAttributedString()
        var lastBlock: Int?
        var formulaBudget = 2_000_000
        for run in document.runs {
            let presentation = run.presentationIntent?.components ?? []
            let current = presentation.first?.identity
            let inline = run.inlinePresentationIntent ?? []
            var code = inline.contains(.code)
            var traits: UIFontDescriptor.SymbolicTraits = []
            if inline.contains(.stronglyEmphasized) { traits.insert(.traitBold) }
            if inline.contains(.emphasized) { traits.insert(.traitItalic) }
            var size = font.pointSize
            var prefix = ""
            var listItem: Int?
            var ordered: Bool?
            var listDepth = 0
            for part in presentation {
                switch part.kind {
                case .header(let level):
                    traits.insert(.traitBold)
                    size *= max(1.05, 1.52 - CGFloat(level - 1) * 0.14)
                case .blockQuote: prefix += "▏ "
                case .orderedList:
                    if ordered == nil { ordered = true }
                    listDepth += 1
                case .unorderedList:
                    if ordered == nil { ordered = false }
                    listDepth += 1
                case .listItem(let ordinal): if listItem == nil { listItem = ordinal }
                case .codeBlock: code = true
                default: break
                }
            }
            if let listItem {
                prefix += String(repeating: "  ", count: max(0, listDepth - 1))
                prefix += ordered == true ? "\(listItem). " : "• "
            }
            if current != lastBlock {
                if result.length > 0 { result.append(NSAttributedString(string: "\n", attributes: base)) }
                if !prefix.isEmpty { result.append(NSAttributedString(string: prefix, attributes: base)) }
                lastBlock = current
            }
            var style = base
            if code {
                style[.font] = UIFont.monospacedSystemFont(ofSize: size * 0.9, weight: .regular)
                style[.backgroundColor] = color.withAlphaComponent(0.1)
            } else {
                let descriptor = font.fontDescriptor
                let styled = descriptor.withSymbolicTraits(descriptor.symbolicTraits.union(traits)) ?? descriptor
                style[.font] = UIFont(descriptor: styled, size: size)
            }
            if inline.contains(.strikethrough) { style[.strikethroughStyle] = NSUnderlineStyle.single.rawValue }
            // Deliberately omit URL/HTML/image attributes. This is a local, read-only surface.
            if run.link != nil { style[.underlineStyle] = NSUnderlineStyle.single.rawValue }
            let lineBreak = inline.contains(.softBreak) || inline.contains(.lineBreak)
            let value = (lineBreak ? "\n" : String(document[run.range].characters)).unicodeScalars
            var start = value.startIndex
            for index in value.indices where !prepared.formulas.isEmpty {
                guard let formula = prepared.formulas[value[index]] else { continue }
                result.append(NSAttributedString(string: String(value[start..<index]), attributes: style))
                if !code, let image = equation(formula, size: size, color: color, budget: &formulaBudget) {
                    if formula.display, result.length > 0, !result.string.hasSuffix("\n") {
                        result.append(NSAttributedString(string: "\n", attributes: base))
                    }
                    result.append(NSAttributedString(attachment: image))
                    if formula.display && value.index(after: index) < value.endIndex {
                        result.append(NSAttributedString(string: "\n", attributes: base))
                    }
                } else {
                    result.append(NSAttributedString(string: formula.original, attributes: style))
                }
                start = value.index(after: index)
            }
            result.append(NSAttributedString(string: String(value[start...]), attributes: style))
        }
        return result.length > 0 ? result : plain
    }

    private static func equation(_ formula: FormulaSource.Formula, size: CGFloat,
                                 color: UIColor, budget: inout Int) -> EquationImage? {
        let latex = formula.latex
        guard !latex.isEmpty, budget > 0, latex.utf8.count <= 768 else { return nil }
        var depth = 0
        var escaped = false
        for c in latex {
            if escaped { escaped = false; continue }
            if c == "\\" { escaped = true; continue }
            if c == "{" { depth += 1 } else if c == "}" { depth -= 1 }
            guard (0...20).contains(depth) else { return nil }
        }
        guard depth == 0, latex.filter({ $0 == "\\" }).count <= 64 else { return nil }
        var r: CGFloat = 0, g: CGFloat = 0, b: CGFloat = 0, a: CGFloat = 0
        guard color.getRed(&r, green: &g, blue: &b, alpha: &a) else { return nil }
        let ink = SwaTex.Color(r: Float(r), g: Float(g), b: Float(b), a: Float(a))
        guard let list = try? SwaTexEngine.displayList(for: latex,
                style: formula.display ? .display : .text, color: ink),
              !list.truncated, !list.items.isEmpty, list.width.isFinite, list.width > 0,
              list.height.isFinite, list.depth.isFinite, list.totalHeight > 0 else { return nil }

        // Fit the inline baseline without clipping italic strokes or accents.
        let em = min(size * (formula.display ? 1.14 : 1), 44)
        let scale = UIGraphicsImageRendererFormat.preferred().scale
        let options = RenderOptions(fontSize: em, padding: ceil(em * 0.15))
        let metrics = DisplayListRenderer.metrics(for: list, options: options)
        let pixels = ceil(metrics.width * scale) * ceil(metrics.height * scale)
        guard metrics.width <= 1800, metrics.height <= 480, metrics.baseline.isFinite,
              pixels > 0, pixels <= CGFloat(budget),
              let bitmap = SwaTexRender.ImageRenderer.image(for: list, options: options, displayScale: scale)
        else { return nil }
        budget -= Int(pixels)
        let image = UIImage(cgImage: bitmap, scale: scale, orientation: .up)
        return EquationImage(source: formula.original, image: image, descent: metrics.height - metrics.baseline, list: list)
    }

    static func selection(in text: NSAttributedString, range: NSRange) -> String? {
        guard range.location != NSNotFound, range.length > 0, range.location >= 0,
              range.length <= text.length, range.location <= text.length - range.length else { return nil }
        var string = ""
        text.enumerateAttribute(.attachment, in: range) { value, part, _ in
            string += (value as? EquationImage)?.source ?? (text.string as NSString).substring(with: part)
        }
        return string
    }
}

class SelectableTextView: UITextView, UITextViewDelegate {
    struct Content: Equatable {
        let text: String
        let outgoing: Bool
        let markdown: Bool
        let scheme: ColorScheme
        let dynamicSize: DynamicTypeSize
        let bold: Bool
        var document = false
        var monospaced = false
    }
    var displayed: Content?

    // UIKit handles a long press on an attachment separately from selection.
    func textView(_ textView: UITextView, menuConfigurationFor textItem: UITextItem,
                  defaultMenu: UIMenu) -> UITextItem.MenuConfiguration? {
        guard isSelectable else { return nil }
        guard case .textAttachment(let attachment) = textItem.content,
              let equation = attachment as? EquationImage else { return .init(menu: defaultMenu) }
        func copyAction(_ title: String, text: String) -> UIAction {
            UIAction(title: title, image: UIImage(systemName: "doc.on.doc")) { _ in
                UIPasteboard.general.string = text
            }
        }
        var actions: [UIAction] = []
        if let symbol = equation.symbol {
            actions.append(copyAction(String(localized: "Copy \(symbol)"), text: symbol))
        }
        actions.append(copyAction(String(localized: "Copy LaTeX"), text: equation.source))
        return .init(preview: nil, menu: UIMenu(children: actions))
    }

    override func copy(_ sender: Any?) {
        if let selection = MessageRenderer.selection(in: attributedText, range: selectedRange) {
            UIPasteboard.general.string = selection
        }
    }
}

// Lift the complete message first. Native text gestures and selection
// handles are only active after the reader chooses a passage.
final class BubbleTextView: SelectableTextView, UIContextMenuInteractionDelegate, UIEditMenuInteractionDelegate {
    private final class BackgroundTap: NSObject, UIGestureRecognizerDelegate {
        weak var bubble: BubbleTextView?

        func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
            guard let bubble, let touched = touch.view else { return false }
            return !touched.isDescendant(of: bubble)
        }

        func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer,
                               shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool { true }
    }

    private let backgroundTap = BackgroundTap()
    private var changingSelection = false
    private lazy var menu = UIEditMenuInteraction(delegate: self)
    var date: Date?
    var shareMessage: (() -> Void)?
    private var afterMenu: (() -> Void)?
    private lazy var outside = UITapGestureRecognizer(target: self, action: #selector(tappedOutside))

    func prepareBubble() {
        // The navigation tint can match the fill of an outgoing bubble.
        tintColor = .systemBlue
        textContainerInset = UIEdgeInsets(top: 11, left: 15, bottom: 11, right: 15)
        isSelectable = false
        addInteraction(UIContextMenuInteraction(delegate: self))
        layer.cornerRadius = 19
        layer.cornerCurve = .continuous
        addInteraction(menu)
        backgroundTap.bubble = self
        outside.delegate = backgroundTap
        outside.cancelsTouchesInView = false
        accessibilityCustomActions = [
            UIAccessibilityCustomAction(name: String(localized: "Copy")) { [weak self] _ in
                guard let self, let source = copyText else { return false }
                UIPasteboard.general.string = source
                clearSelection()
                return true
            },
            UIAccessibilityCustomAction(name: String(localized: "Select text")) { [weak self] _ in
                guard let self else { return false }
                return beginSelection(at: .zero)
            }
        ]
    }

    func contextMenuInteraction(_ interaction: UIContextMenuInteraction,
                                configurationForMenuAtLocation point: CGPoint) -> UIContextMenuConfiguration? {
        guard !isSelectable, let source = displayed?.text else { return nil }
        let title = date?.formatted(.dateTime.day().month(.abbreviated).hour().minute()) ?? ""
        let formula = equation(at: point)
        return UIContextMenuConfiguration(identifier: nil, previewProvider: nil) { [weak self] _ in
            func copy(_ title: String, _ value: String) -> UIAction {
                UIAction(title: title, image: UIImage(systemName: "doc.on.doc")) { [weak self] _ in
                    guard let self, window != nil, displayed?.text == source else { return }
                    UIPasteboard.general.string = value
                }
            }
            var actions = [
                copy(String(localized: "Copy"), source),
                UIAction(title: String(localized: "Select text"), image: UIImage(systemName: "text.cursor")) { [weak self] _ in
                    self?.afterMenu = { [weak self] in
                        guard let self, displayed?.text == source else { return }
                        beginSelection(at: point)
                    }
                }
            ]
            if let symbol = formula?.symbol {
                actions.append(copy(String(localized: "Copy \(symbol)"), symbol))
            }
            if let formula, formula.source != source {
                actions.append(copy(String(localized: "Copy LaTeX"), formula.source))
            }
            actions.append(UIAction(title: String(localized: "Share message"), image: UIImage(systemName: "square.and.arrow.up")) { [weak self] _ in
                self?.afterMenu = { [weak self] in
                    guard let self, window != nil, displayed?.text == source else { return }
                    shareMessage?()
                }
            })
            return UIMenu(title: title, children: actions)
        }
    }

    func contextMenuInteraction(_ interaction: UIContextMenuInteraction,
                                willEndFor configuration: UIContextMenuConfiguration,
                                animator: UIContextMenuInteractionAnimating?) {
        let finish = { [weak self] in
            guard let self else { return }
            let action = afterMenu
            afterMenu = nil
            action?()
        }
        if let animator { animator.addCompletion(finish) }
        else { DispatchQueue.main.async(execute: finish) }
    }

    @discardableResult
    func beginSelection(at point: CGPoint) -> Bool {
        guard let window, attributedText.length > 0 else { return false }
        changingSelection = true
        defer { changingSelection = false }
        isSelectable = true
        guard becomeFirstResponder() else { clearSelection(); return false }
        if let passage = passage(at: point), !passage.isEmpty {
            selectedTextRange = passage
        } else {
            selectedRange = NSRange(location: 0, length: attributedText.length)
        }
        if outside.view == nil {
            // Observe content taps without competing with the edit menu overlay.
            var page: UIView = self
            while let parent = page.superview, parent !== window { page = parent }
            page.addGestureRecognizer(outside)
        }
        menu.presentEditMenu(with: UIEditMenuConfiguration(identifier: nil, sourcePoint: point))
        return true
    }

    private func passage(at point: CGPoint) -> UITextRange? {
        if let character = characterRange(at: point), !character.isEmpty,
           let word = tokenizer.rangeEnclosingPosition(character.start, with: .word, inDirection: .storage(.forward)),
           !word.isEmpty { return word }
        guard let position = closestPosition(to: point) else { return nil }
        for direction in [UITextStorageDirection.forward, .backward] {
            if let word = tokenizer.rangeEnclosingPosition(position, with: .word, inDirection: .storage(direction)),
               !word.isEmpty { return word }
        }
        return characterRange(at: point)
    }

    func textViewDidChangeSelection(_ textView: UITextView) {
        guard !changingSelection, isSelectable else { return }
        if selectedRange.length == 0 { clearSelection() }
    }

    func editMenuInteraction(_ interaction: UIEditMenuInteraction, menuFor configuration: UIEditMenuConfiguration,
                             suggestedActions: [UIMenuElement]) -> UIMenu? {
        let copy = UIAction(title: String(localized: "Copy"), image: UIImage(systemName: "doc.on.doc")) { [weak self] _ in
            self?.copy(nil)
        }
        return UIMenu(children: [copy])
    }

    private func equation(at point: CGPoint) -> EquationImage? {
        // An attachment occupies a single code unit. UIKit may report the
        // caret immediately after it rather than a character under the finger.
        if attributedText.length == 1 {
            return attributedText.attribute(.attachment, at: 0, effectiveRange: nil) as? EquationImage
        }
        guard let caret = closestPosition(to: point) else { return nil }
        let index = offset(from: beginningOfDocument, to: caret)
        for i in [index, index - 1] where i >= 0 && i < attributedText.length {
            guard let equation = attributedText.attribute(.attachment, at: i, effectiveRange: nil) as? EquationImage,
                  let start = position(from: beginningOfDocument, offset: i),
                  let end = position(from: start, offset: 1), let range = textRange(from: start, to: end),
                  firstRect(for: range).contains(point) else { continue }
            return equation
        }
        return nil
    }

    func editMenuInteraction(_ interaction: UIEditMenuInteraction,
                             targetRectFor configuration: UIEditMenuConfiguration) -> CGRect {
        guard let selection = selectedTextRange else { return bounds }
        return firstRect(for: selection)
    }

    var copyText: String? {
        if !isSelectable { return displayed?.text }
        guard isFirstResponder, selectedRange.length > 0 else { return nil }
        return MessageRenderer.selection(in: attributedText, range: selectedRange)
    }

    override func copy(_ sender: Any?) {
        guard isSelectable, let copyText else { return }
        UIPasteboard.general.string = copyText
        clearSelection()
    }

    @objc private func tappedOutside() {
        if !bounds.contains(outside.location(in: self)) { clearSelection() }
    }

    override func resignFirstResponder() -> Bool {
        guard super.resignFirstResponder() else { return false }
        clearSelection()
        return true
    }

    func clearSelection() {
        guard isSelectable else { return }
        outside.view?.removeGestureRecognizer(outside)
        menu.dismissMenu()
        isSelectable = false
        selectedRange = NSRange(location: 0, length: 0)
        if isFirstResponder { _ = super.resignFirstResponder() }
    }

    override func willMove(toWindow newWindow: UIWindow?) {
        if newWindow !== window { afterMenu = nil; clearSelection() }
        super.willMove(toWindow: newWindow)
    }
}

final class ReaderTextView: SelectableTextView {
    override func layoutSubviews() {
        super.layoutSubviews()
        let side = displayed?.monospaced == true ? 21 : max(21, (bounds.width - 738) / 2)
        let inset = UIEdgeInsets(top: 24, left: side, bottom: 40, right: side)
        if textContainerInset != inset { textContainerInset = inset }
    }
}

struct MessageText: UIViewRepresentable {
    let text: String
    var outgoing = false
    var bubbleDate: Date?
    var shareMessage: (() -> Void)?
    var document = false
    var markdown = true
    var monospaced = false
    @Environment(\.colorScheme) private var scheme
    @Environment(\.dynamicTypeSize) private var dynamicSize
    @Environment(\.legibilityWeight) private var weight

    func makeUIView(context: Context) -> UITextView {
        let view: SelectableTextView = document ? ReaderTextView() :
            (bubbleDate != nil ? BubbleTextView() : SelectableTextView())
        view.delegate = view
        view.isEditable = false
        view.isSelectable = true
        view.isScrollEnabled = document
        view.dataDetectorTypes = []
        view.backgroundColor = .clear
        view.textContainerInset = document ? UIEdgeInsets(top: 24, left: 21, bottom: 40, right: 21) : .zero
        view.textContainer.lineFragmentPadding = 0
        view.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        (view as? BubbleTextView)?.prepareBubble()
        return view
    }

    func updateUIView(_ uiView: UITextView, context: Context) {
        guard let view = uiView as? SelectableTextView else { return }
        if let bubble = view as? BubbleTextView {
            bubble.date = bubbleDate
            bubble.shareMessage = shareMessage
            bubble.backgroundColor = UIColor(outgoing ? Color.outgoingBubble : Color.field)
        }
        let key = SelectableTextView.Content(text: text, outgoing: outgoing, markdown: markdown,
                                             scheme: scheme, dynamicSize: dynamicSize, bold: weight == .bold,
                                             document: document, monospaced: monospaced)
        guard view.displayed != key else { return }
        (view as? BubbleTextView)?.clearSelection()
        let color: UIColor = outgoing || scheme == .dark ? .white : .black
        let category = UIContentSizeCategory(dynamicSize)
        let traits = UITraitCollection(traitsFrom: [
            UITraitCollection(preferredContentSizeCategory: category),
            UITraitCollection(legibilityWeight: weight == .bold ? .bold : .regular)
        ])
        let bodyFont = UIFont.preferredFont(forTextStyle: .body, compatibleWith: traits)
        let font = document && monospaced
            ? UIFont.monospacedSystemFont(ofSize: bodyFont.pointSize * 0.88, weight: weight == .bold ? .medium : .regular)
            : bodyFont
        view.attributedText = MessageRenderer.render(text, font: font, color: color, markdown: markdown,
                                                     reading: document && !monospaced)
        view.displayed = key
        if document { view.setNeedsLayout() }
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView: UITextView, context: Context) -> CGSize? {
        guard !document, let width = proposal.width, width.isFinite, width > 0 else { return nil }
        let size = uiView.sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude))
        return CGSize(width: min(width, ceil(size.width)), height: ceil(size.height))
    }
}
