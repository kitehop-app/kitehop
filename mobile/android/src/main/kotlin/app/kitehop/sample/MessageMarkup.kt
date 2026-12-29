package app.kitehop.sample

import org.commonmark.node.*
import org.commonmark.parser.Parser
import org.commonmark.parser.beta.InlineContentParser
import org.commonmark.parser.beta.InlineContentParserFactory
import org.commonmark.parser.beta.ParsedInline

// Keep the original record for whole-message copy. Native selections use
// offsets in the displayed string, never in the Markdown source.
internal data class Formatted(val text: String, val styles: List<Decoration>)
internal enum class Format { Strong, Emphasis, Code, Heading, Quote, Link, Math }
internal data class Decoration(
    val start: Int, val end: Int, val kind: Format, val level: Int = 0, val formula: Formula? = null,
)

// The same gesture must begin and end outside a selection. The native
// detector handles long presses, dragging and double taps.
internal class MessageTap {
    private var pending: Long? = null
    fun down(time: Long, selected: Boolean) { pending = time.takeUnless { selected } }
    fun cancel() { pending = null }
    fun confirm(time: Long, selected: Boolean): Boolean {
        if (pending != time) return false
        cancel()
        return !selected
    }
}

internal fun selectedText(value: CharSequence, start: Int, end: Int): String? {
    if (start == end || start !in 0..value.length || end !in 0..value.length) return null
    return value.subSequence(minOf(start, end), maxOf(start, end)).toString()
}

internal val Record.picture get() = file.substringAfterLast('.', "").lowercase(java.util.Locale.ROOT) in
    listOf("png", "jpg", "jpeg", "gif", "webp", "bmp", "heic", "avif")

internal enum class CopyKind { Source, Picture, Filename }
internal val Record.copyKind get() = when {
    text.isNotEmpty() -> CopyKind.Source
    picture -> CopyKind.Picture
    else -> CopyKind.Filename
}

private class MathNode(val source: String, val body: String, val display: Boolean) : CustomNode()

// Register before CommonMark interprets backslash escapes. The parser
// consumes fenced, indented and inline code without invoking this extension.
private object MathDelimiters : InlineContentParserFactory {
    override fun getTriggerCharacters() = setOf('$', '\\')
    override fun create() = InlineContentParser { input ->
        val s = input.scanner()
        val begin = s.position()
        val close = when {
            s.next("$$") -> "$$"
            s.next('$') -> "$"
            s.next("\\(") -> "\\)"
            s.next("\\[") -> "\\]"
            else -> return@InlineContentParser ParsedInline.none()
        }
        val display = close == "$$" || close == "\\]"
        val start = s.position()
        if (close == "$" && s.peek().isWhitespace()) return@InlineContentParser ParsedInline.none()
        for (i in 0..1024) {
            if (!s.hasNext() || !display && s.peek() == '\n') break
            val stop = s.position()
            if (s.next(close)) {
                val body = s.getSource(start, stop).content
                if (body.isBlank()) break
                if (close == "$") {
                    val last = body.last()
                    val next = s.peek()
                    if (last.isWhitespace() || next.isDigit() || next == '$') break
                    // Keep the next opener in currency mixed with formulas
                    // and preserve shell paths with multiple variables.
                    val afterPrice = body.first().isDigit() &&
                        (last in "，。；！？" || Character.UnicodeScript.of(last.code) == Character.UnicodeScript.HAN)
                    if ((next in 'a'..'z' || next in 'A'..'Z' || next == '\\' || next == '(') &&
                        (afterPrice || last in "(/:（：")) break
                }
                val source = s.getSource(begin, s.position()).content
                return@InlineContentParser ParsedInline.of(MathNode(source, body, display), s.position())
            }
            if (s.peek() == '`') break
            if (s.next('\\') && !s.hasNext()) break
            s.next()
        }
        ParsedInline.none()
    }
}

private val parser = Parser.builder().customInlineContentParserFactory(MathDelimiters).build()
private const val MAX_FORMATTED = 16_384

internal fun largeMessage(source: String) =
    source.length > MAX_FORMATTED || source.count { it == '\n' || it == '\r' } > 128

// Bound individual Android text layouts even for a message consisting
// entirely of newlines. Splitting never drops a character or splits UTF-16.
internal fun rawParts(text: String): List<String> = buildList {
    var start = 0
    while (start < text.length) {
        var end = start
        var lines = 0
        while (end < text.length && end - start < 2048 && lines < 96) {
            if (text[end] == '\n' || text[end] == '\r') lines++
            end++
        }
        if (end < text.length && (text[end - 1].isHighSurrogate() || text[end - 1] == '\r' && text[end] == '\n')) end++
        add(text.substring(start, end))
        start = end
    }
}

internal fun formatMessage(source: String): Formatted {
    fun plain() = Formatted(source, emptyList())
    if (largeMessage(source)) return plain()
    return try {
        MessageBody().format(parser.parse(source)).takeIf { it.text.isNotBlank() } ?: plain()
    } catch (_: Exception) {
        plain()
    } catch (_: StackOverflowError) {
        plain()
    }
}

// No HTML renderer, resource loader, URL spans or embedded documents.
private class MessageBody {
    private val out = StringBuilder()
    private val styles = mutableListOf<Decoration>()
    private var nodes = 0
    private var math = 0

    fun format(root: Node): Formatted {
        visit(root, 0, 0)
        return Formatted(out.toString(), styles)
    }

    private fun visit(node: Node, depth: Int, index: Int) {
        require(++nodes <= 1024 && depth <= 28)
        if (node is Block && node.previous != null) out.append(if (node is ListItem) "\n" else "\n\n")
        val start = out.length
        fun style(kind: Format, level: Int = 0, formula: Formula? = null) {
            if (start < out.length) styles += Decoration(start, out.length, kind, level, formula)
        }
        fun children() {
            var child = node.firstChild
            var i = 0
            while (child != null) {
                visit(child, depth + 1, i++)
                child = child.next
            }
        }
        when (node) {
            is Text -> out.append(node.literal)
            is SoftLineBreak, is HardLineBreak -> out.append('\n')
            is ThematicBreak -> out.append("────────")
            is StrongEmphasis -> { children(); style(Format.Strong) }
            is Emphasis -> { children(); style(Format.Emphasis) }
            is Heading -> { children(); style(Format.Heading, node.level) }
            is BlockQuote -> { children(); style(Format.Quote) }
            is Code -> { out.append(node.literal); style(Format.Code) }
            is FencedCodeBlock -> { out.append(node.literal.removeSuffix("\n")); style(Format.Code) }
            is IndentedCodeBlock -> { out.append(node.literal.removeSuffix("\n")); style(Format.Code) }
            is HtmlInline -> out.append(node.literal)
            is HtmlBlock -> out.append(node.literal)
            is Link -> { children(); style(Format.Link) }
            is Image -> { children(); if (out.length == start) out.append(node.destination) }
            is ListItem -> {
                val order = node.parent as? OrderedList
                out.append(if (order == null) "• " else "${(order.markerStartNumber ?: 1) + index}. ")
                children()
            }
            is MathNode -> {
                require(++math <= 32)
                val parsed = parseFormula(node.body, node.display)
                if (parsed == null) out.append(node.source) else {
                    // A display span owns its paragraph, even inside an emphasis or link.
                    if (node.display && out.isNotEmpty() && out.last() != '\n') out.append('\n')
                    val from = out.length
                    out.append(node.source.replace('\n', ' '))
                    styles += Decoration(from, out.length, Format.Math, if (node.display) 1 else 0, parsed)
                    if (node.display) {
                        var parent: Node = node
                        while (parent.next == null && parent.parent != null && parent.parent !is Block)
                            parent = parent.parent
                        val next = parent.next
                        if (next != null && next !is SoftLineBreak && next !is HardLineBreak) out.append('\n')
                    }
                }
            }
            else -> children()
        }
    }
}
