import XCTest
import UIKit
import PDFKit
@testable import KiteHopSample

final class MessageRenderingTests: XCTestCase {
    @MainActor private func render(_ text: String, markdown: Bool = true) -> NSAttributedString {
        MessageRenderer.render(text, font: .systemFont(ofSize: 17), color: .black, markdown: markdown)
    }

    private func images(_ text: NSAttributedString) -> [NSTextAttachment] {
        var result: [NSTextAttachment] = []
        text.enumerateAttribute(.attachment, in: NSRange(location: 0, length: text.length)) { value, _, _ in
            if let image = value as? NSTextAttachment { result.append(image) }
        }
        return result
    }

    @MainActor func testAllDelimitersRenderAndSelectionKeepsOnlyChosenRange() throws {
        let input = #"""
        Price $12 and $20. This is **bold** and $x^2$.
        $$\frac{a}{b}$$
        Inline \(\sqrt{2}\)
        \[
        \int_0^1 x\,dx
        \]
        """#
        let text = render(input)
        let equations = images(text)
        XCTAssertEqual(equations.count, 4)
        for equation in equations {
            XCTAssertNotNil(equation.image)
            XCTAssertGreaterThan(equation.bounds.height, 1)
        }
        XCTAssertTrue(text.string.contains("$12 and $20"))
        let content = text.string as NSString
        XCTAssertEqual(MessageRenderer.selection(in: text, range: content.range(of: "bold")), "bold")
        XCTAssertEqual(MessageRenderer.selection(in: text, range: content.range(of: "\u{fffc}")), "$x^2$")
        XCTAssertNil(MessageRenderer.selection(in: text, range: NSRange(location: 0, length: 0)))
        XCTAssertNil(MessageRenderer.selection(in: text, range: NSRange(location: NSNotFound, length: 3)))
        let emoji = render("a👨‍👩‍👧‍👦 中 **text**")
        let chosen = (emoji.string as NSString).range(of: "👨‍👩‍👧‍👦 中")
        XCTAssertEqual(MessageRenderer.selection(in: emoji, range: chosen), "👨‍👩‍👧‍👦 中")
    }

    @MainActor func testFormulaCopyOffersSymbolsOnlyForSingleGlyphsAndRetainsTheOriginal() throws {
        for (source, symbol) in [(#"$\delta$"#, "δ"), (#"\[\Delta\]"#, "Δ"), (#"\(\alpha\)"#, "α"), (#"$\infty$"#, "∞")] {
            let text = render(source)
            let item = try XCTUnwrap(images(text).first as? EquationImage)
            XCTAssertEqual(item.symbol, symbol)
            XCTAssertEqual(item.accessibilityLabel, symbol)
            XCTAssertEqual(item.source, source)
            XCTAssertEqual(MessageRenderer.selection(in: text, range: NSRange(location: 0, length: 1)), source)
        }
        for source in [#"$\delta + \beta$"#, #"$$\frac{1}{2}$$"#, #"$a_b$"#,
                       #"$\mathbb{R}$"#, #"$\mathcal{L}$"#, #"$\mathfrak{g}$"#] {
            let item = try XCTUnwrap(images(render(source)).first as? EquationImage)
            XCTAssertNil(item.symbol)
            XCTAssertEqual(item.accessibilityLabel, source)
            XCTAssertEqual(item.source, source)
        }
    }

    @MainActor func testBubbleSelectionKeepsOriginalUntilChoosingAPassage() throws {
        let window = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { ($0 as? UIWindowScene)?.keyWindow }.first)
        let bubble = BubbleTextView(frame: CGRect(x: 12, y: 140, width: 285, height: 66))
        let source = #"**Plan** for Friday $\delta$"#
        bubble.isEditable = false
        bubble.isScrollEnabled = false
        bubble.prepareBubble()
        bubble.displayed = .init(text: source, outgoing: false, markdown: true,
                                 scheme: .light, dynamicSize: .large, bold: false)
        bubble.attributedText = render(source)
        window.addSubview(bubble)
        defer { bubble.removeFromSuperview() }
        bubble.layoutIfNeeded()
        let start = try XCTUnwrap(bubble.position(from: bubble.beginningOfDocument, offset: 9))
        let end = try XCTUnwrap(bubble.position(from: start, offset: 6))
        let frame = bubble.firstRect(for: try XCTUnwrap(bubble.textRange(from: start, to: end)))
        let point = CGPoint(x: frame.midX, y: frame.midY)
        let interaction = try XCTUnwrap(bubble.interactions.compactMap { $0 as? UIContextMenuInteraction }.first)
        XCTAssertNotNil(bubble.contextMenuInteraction(interaction, configurationForMenuAtLocation: point))
        XCTAssertFalse(bubble.isSelectable)
        XCTAssertEqual(bubble.selectedRange.length, 0)
        XCTAssertEqual(bubble.copyText, source)
        XCTAssertTrue(bubble.beginSelection(at: point))
        XCTAssertEqual(bubble.copyText, "Friday")
        bubble.selectedRange = NSRange(location: 9, length: bubble.attributedText.length - 9)
        XCTAssertEqual(bubble.copyText, #"Friday $\delta$"#)
        bubble.clearSelection()
        XCTAssertFalse(bubble.isFirstResponder)
        XCTAssertEqual(bubble.selectedRange.length, 0)
        XCTAssertEqual(bubble.copyText, source)
        XCTAssertTrue(bubble.beginSelection(at: point))
        XCTAssertNil(bubble.contextMenuInteraction(interaction, configurationForMenuAtLocation: point))
        bubble.removeFromSuperview()
        XCTAssertFalse(bubble.isSelectable)
        XCTAssertEqual(bubble.selectedRange.length, 0)
    }

    @MainActor func testCopyFromMixedSelectionRetainsOnlyTheSelectedTextAndFormula() throws {
        let text = render(#"👋 **结果** $\delta$ 和 $\alpha$ end"#)
        let chosen = (text.string as NSString).range(of: "结果 \u{fffc} 和")
        XCTAssertEqual(MessageRenderer.selection(in: text, range: chosen), #"结果 $\delta$ 和"#)
        XCTAssertEqual(images(render(#"δ `$\delta$`"#)).count, 0)
    }

    @MainActor func testStructuredEquationsRenderAndCopyVerbatim() throws {
        for latex in [
            #"\begin{pmatrix} 1 & 2 \\ 3 & 4 \end{pmatrix}"#,
            #"\begin{cases} x^2 & x \ge 0 \\ -x & x < 0 \end{cases}"#,
            #"\begin{aligned} a &= b+c \\ &= d \end{aligned}"#,
            #"\sum_{k=0}^{n}\binom{n}{k} = 2^n"#,
            #"\lim_{x \to 0}\frac{\sin x}{x} = 1"#,
            #"\overbrace{a+b+c}^{3\text{ terms}}"#
        ] {
            let source = "$$" + latex + "$$"
            let text = render(source)
            let image = try XCTUnwrap(images(text).first, latex)
            XCTAssertGreaterThan(image.bounds.height, 4, latex)
            let range = (text.string as NSString).range(of: "\u{fffc}")
            XCTAssertEqual(MessageRenderer.selection(in: text, range: range), source, latex)
        }
    }

    @MainActor func testFractionIsNotUpsideDown() throws {
        // A wide numerator has much more ink than a single digit below the bar.
        let fraction = render(#"$$\frac{888888}{1}$$"#)
        let cg = try XCTUnwrap(images(fraction).first?.image?.cgImage)
        let height = cg.height * 2 / 5
        func coverage(y: Int) throws -> Int {
            let region = CGRect(x: 0, y: y, width: cg.width, height: height)
            let crop = try XCTUnwrap(cg.cropping(to: region))
            var rgba = [UInt8](repeating: 0, count: crop.width * crop.height * 4)
            return try rgba.withUnsafeMutableBytes { buffer in
                let context = try XCTUnwrap(CGContext(data: buffer.baseAddress, width: crop.width,
                    height: crop.height, bitsPerComponent: 8, bytesPerRow: crop.width * 4,
                    space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue))
                context.draw(crop, in: CGRect(origin: .zero, size: region.size))
                return stride(from: 3, to: buffer.count, by: 4).reduce(0) { $0 + Int(buffer[$1]) }
            }
        }
        let upper = try coverage(y: 0)
        let lower = try coverage(y: cg.height - height)
        XCTAssertGreaterThan(lower, 0)
        XCTAssertGreaterThan(upper, lower * 2)
    }

    @MainActor func testCodeDelimitersNeverConsumeAdjacentFormulas() {
        for text in ["```$a``` and $x^2$", #"Use \` then $x^2$ and `echo $a`"#] {
            XCTAssertEqual(FormulaSource(text).formulas.values.map(\.latex), ["x^2"])
        }
        let repeated = String(repeating: "$shell$ ", count: 60)
        let source = """
        Compare `$a` and `$b`
        Prefix `$`($x^2$)
        ```shell
        echo $$
        \\(a\\)
        ```

        $$y+z$$

        ~~~
        \(repeated)
        ~~~

        $w$
        """
        let tokens = FormulaSource(source)
        XCTAssertEqual(Set(tokens.formulas.values.map(\.latex)), ["x^2", "y+z", "w"])
        let content = render(source)
        XCTAssertEqual(images(content).count, 3)
        XCTAssertTrue(content.string.contains("Compare $a and $b"))
        XCTAssertTrue(content.string.contains("echo $$"))
    }

    @MainActor func testUnicodeAndWideAttachmentsPreserveContent() throws {
        let source = "\u{e000} $x$\u{0301}"
        let text = render(source)
        XCTAssertEqual(images(text).count, 1)
        let copied = MessageRenderer.selection(in: text, range: NSRange(location: 0, length: text.length))
        XCTAssertEqual(copied, source)
        let wide = render("$" + String(repeating: "x+", count: 20) + "y$")
        let image = try XCTUnwrap(images(wide).first)
        let layout = NSTextContentStorage()
        let line = CGRect(x: 0, y: 0, width: 120, height: 35)
        let box = image.attachmentBounds(for: [:], location: layout.documentRange.location, textContainer: nil,
                                         proposedLineFragment: line, position: .zero)
        XCTAssertEqual(box.width, 120, accuracy: 0.1)
        XCTAssertGreaterThan(box.height, 0)
        let bold = MessageRenderer.render("*text*", font: .boldSystemFont(ofSize: 18), color: .black, markdown: true)
        let font = try XCTUnwrap(bold.attribute(.font, at: 0, effectiveRange: nil) as? UIFont)
        XCTAssertTrue(font.fontDescriptor.symbolicTraits.contains(.traitBold))
    }

    @MainActor func testPricesAndPathsDoNotConsumeFormulasInChinese() {
        let input = "花了 $5，结果是$x^2$，验证 $x$后接中文。$HOME/$USER"
        let tokens = FormulaSource(input)
        XCTAssertEqual(Set(tokens.formulas.values.map(\.latex)), ["x^2", "x"])
        let text = render(input)
        XCTAssertEqual(images(text).count, 2)
        XCTAssertEqual(text.string, "花了 $5，结果是\u{fffc}，验证 \u{fffc}后接中文。$HOME/$USER")
        XCTAssertEqual(render("$HOME/$USER").string, "$HOME/$USER")
    }

    @MainActor func testMarkupCodeCurrencyAndLiteralFallback() throws {
        let input = #"""
        # Heading
        > **bold** *emphasis*
        - first
        - second
        1. Table
        2. Note

        Inline `$a^2$` and \$12.50, prices $5, $10, and $20.

        ```
        $x$ + \(x^2\)
        ```
        """#
        let text = render(input)
        XCTAssertTrue(images(text).isEmpty)
        XCTAssertTrue(text.string.contains("• first"))
        XCTAssertTrue(text.string.contains("2. Note"))
        XCTAssertTrue(text.string.contains("▏ "))
        XCTAssertTrue(text.string.contains("$a^2$"))
        XCTAssertTrue(text.string.contains(#"$x$ + \(x^2\)"#))
        let headerFont = try XCTUnwrap(text.attribute(.font, at: 0, effectiveRange: nil) as? UIFont)
        XCTAssertGreaterThan(headerFont.pointSize, 17)
        XCTAssertTrue(headerFont.fontDescriptor.symbolicTraits.contains(.traitBold))
        let invalid = #"$\unknowncommand{x}$"#
        XCTAssertEqual(render(invalid).string, invalid)
        XCTAssertEqual(render(input, markdown: false).string, input)
        let unsafe = render("[test](https://example.test/) ![pic](https://example.test/photo.jpg)")
        XCTAssertTrue(images(unsafe).isEmpty)
        XCTAssertNil(unsafe.attribute(.link, at: 0, effectiveRange: nil))
    }

    func testPhotoTileKeepsItsSizeWhileDownloading() {
        let chat = Chat(id: "A", name: "A", primary: true, device: "local", grouped: true, pending: false,
                        revision: 1, incoming: false, icon: nil, lastMessage: nil, authorName: nil, members: nil, pendingDevices: nil)
        func reserves(_ file: String, size: Int64?, complete: Bool) -> Bool {
            let message = Message(id: "image", timeMs: 0, author: "other", text: nil, file: file)
            let state = FileState(id: "image", size: size, complete: complete, state: "")
            return HistoryItem(chat: chat, message: message, author: "Other", file: state).reservesPhotoTile
        }
        for complete in [false, true] {
            XCTAssertTrue(reserves("picture.png", size: nil, complete: complete))
            XCTAssertTrue(reserves("picture.png", size: 8192, complete: complete))
            XCTAssertFalse(reserves("large.png", size: 9 * 1024 * 1024, complete: complete))
            XCTAssertFalse(reserves("report.pdf", size: 8192, complete: complete))
        }
    }

    @MainActor func testCopyRoutingPreservesSourceAndImageBytes() throws {
        let chat = Chat(id: "A", name: "A", primary: true, device: "local", grouped: true, pending: false,
                        revision: 1, incoming: false, icon: nil, lastMessage: nil, authorName: nil, members: nil, pendingDevices: nil)
        func item(_ caption: String?, _ name: String?) -> HistoryItem {
            let message = Message(id: "1", timeMs: 0, author: "local", text: caption, file: name)
            return HistoryItem(chat: chat, message: message, author: "Local", file: nil)
        }
        XCTAssertEqual(MessageCopy(item("**Hello** $x$", nil)), .text("**Hello** $x$"))
        XCTAssertEqual(MessageCopy(item("**note**", "image.png")), .text("**note**"))
        XCTAssertEqual(MessageCopy(item("**note**", "image.png"), attachment: true), .image)
        XCTAssertEqual(MessageCopy(item("**note**", "draft.pdf"), attachment: true), .filename("draft.pdf"))
        XCTAssertEqual(MessageCopy(item(nil, "image.png")), .image)
        XCTAssertEqual(MessageCopy(item(nil, "report.pdf")), .filename("report.pdf"))
        let file = try Attachment(name: "image.png")
        let bytes = try XCTUnwrap(UIImage(named: "KiteMark")?.pngData())
        try bytes.write(to: file.url)
        let result = try MessageCopy.imageData(file)
        XCTAssertEqual(result.0, bytes)
        XCTAssertEqual(result.1, "public.png")
        try Data("<html>not an image</html>".utf8).write(to: file.url)
        XCTAssertThrowsError(try MessageCopy.imageData(file))
    }

    func testOnlyReadersFollowingTheEndTrackAChangingComposer() {
        let viewport = ConversationViewport()
        XCTAssertFalse(viewport.moveInput(to: 814))
        viewport.end = 800
        XCTAssertTrue(viewport.followsEnd)
        viewport.jumpToEnd()
        viewport.end = 1106
        XCTAssertTrue(viewport.followsEnd)
        XCTAssertTrue(viewport.moveInput(to: 614))
        viewport.end = 1257
        viewport.readerScrolled()
        XCTAssertFalse(viewport.followsEnd)
        XCTAssertFalse(viewport.moveInput(to: 572))
        viewport.pause()
        XCTAssertFalse(viewport.followsEnd)
        viewport.jumpToEnd()
        viewport.end = 570
        viewport.pause()
        XCTAssertTrue(viewport.followsEnd)
    }

    @MainActor func testAnOlderExportNeverOverwritesTheLatestCopy() {
        let order = ImageCopyOrder()
        let first = order.begin(message: "first", changeCount: 7)
        let second = order.begin(message: "second", changeCount: 7)
        XCTAssertFalse(order.current(first, message: "first", changeCount: 7))
        order.cancel(first)
        XCTAssertTrue(order.current(second, message: "second", changeCount: 7))
        XCTAssertFalse(order.current(second, message: "other", changeCount: 7))
        XCTAssertFalse(order.current(second, message: "second", changeCount: 8))
        order.cancel(second)
        XCTAssertFalse(order.current(second, message: "second", changeCount: 7))
        XCTAssertFalse(order.current(first, message: "first", changeCount: 7))
    }

    func testLocalPreviewTypesAndReadingLimits() throws {
        XCTAssertEqual(PreviewKind("1.JpG"), .image)
        XCTAssertEqual(PreviewKind("1.PDF"), .pdf)
        XCTAssertEqual(PreviewKind("post.md"), .markdown)
        for type in ["txt", "json", "html", "svg", "js", "webloc", "webarchive", "eml", "inetloc", "mailloc", "ftploc", "fileloc", "shtml"] {
            XCTAssertEqual(PreviewKind("test." + type), .text)
        }
        XCTAssertEqual(PreviewKind("1.unknownExtension"), .system)
        let source = try Attachment(name: "check.md")
        let content = "# 全文\n\n**Hello** 👋"
        try Data(content.utf8).write(to: source.url)
        XCTAssertEqual(try PreviewKind.readText(source.url), content)
        try Data([0, 1, 2]).write(to: source.url)
        XCTAssertThrowsError(try PreviewKind.readText(source.url))
        try Data(repeating: 65, count: 2 * 1024 * 1024 + 1).write(to: source.url)
        XCTAssertThrowsError(try PreviewKind.readText(source.url))
    }

    @MainActor func testSmallImageStartsCenteredAndRecentersAfterRotation() throws {
        let image = try XCTUnwrap(UIImage(named: "KiteMark"))
        let view = ImageViewport(image: image)
        for size in [CGSize(width: 360, height: 660), CGSize(width: 660, height: 360)] {
            view.frame = CGRect(origin: .zero, size: size)
            view.layoutIfNeeded()
            XCTAssertEqual(view.zoomScale, 1)
            XCTAssertEqual(view.contentOffset.x, (image.size.width - size.width) / 2, accuracy: 1)
            XCTAssertEqual(view.contentOffset.y, (image.size.height - size.height) / 2, accuracy: 1)
        }
    }

    @MainActor func testImageViewportFitsAndZooms() throws {
        let image = try XCTUnwrap(UIImage(named: "KiteMark"))
        let view = ImageViewport(image: image)
        view.frame = CGRect(x: 0, y: 0, width: 60, height: 90)
        view.layoutIfNeeded()
        XCTAssertEqual(view.minimumZoomScale, 0.6, accuracy: 0.01)
        XCTAssertEqual(view.zoomScale, view.minimumZoomScale, accuracy: 0.01)
        XCTAssertNotNil(view.pinchGestureRecognizer)
        view.setZoomScale(1.6, animated: false)
        XCTAssertGreaterThan(view.contentSize.width, view.frame.width)
        XCTAssertGreaterThan(view.contentSize.height, view.frame.height)
        XCTAssertTrue(view.panGestureRecognizer.isEnabled)
    }
}
