package app.kitehop.sample

internal object MessageMarkupTest {
    fun verify() {
        val sample = formatMessage("# Title\n\n> **Bold** and *italic*\n\n4. One\n5. Two\n\n- Three\n- Four")
        check(sample.text == "Title\n\nBold and italic\n\n4. One\n5. Two\n\n• Three\n• Four") { sample.text }
        check(sample.styles.map { it.kind }.containsAll(listOf(Format.Heading, Format.Quote, Format.Strong, Format.Emphasis)))
        check(selectedText(sample.text, 11, 7) == "Bold")
        check(selectedText(sample.text, -1, 3) == null && selectedText(sample.text, 1, 1) == null)
        val tap = MessageTap()
        tap.down(1L, false)
        check(tap.confirm(1L, false) && !tap.confirm(1L, false))
        tap.down(2L, true)
        check(!tap.confirm(2L, false)) // TextView cleared its selection on up.
        tap.down(3L, false)
        check(!tap.confirm(3L, true)) // The gesture selected a word.
        tap.down(4L, false)
        tap.cancel()
        check(!tap.confirm(4L, false))
        tap.down(5L, false)
        tap.down(6L, false)
        check(!tap.confirm(5L, false) && tap.confirm(6L, false))
        val file = Record("r", "m", "d", 1, "", "notes.txt")
        check(file.copyKind == CopyKind.Filename && file.copy(file = "x.JPG").copyKind == CopyKind.Picture)
        check(file.copy(file = "photo.HEIC").copyKind == CopyKind.Picture)
        val caption = file.copy(text = "**raw**", file = "x.png")
        check(caption.copyKind == CopyKind.Source && caption.text == "**raw**")
        val prices = "It costs \$5.00 or \$10, not \$ 15. Prices: \$3-\$4"
        check(formatMessage(prices).let { it.text == prices && it.styles.isEmpty() })
        val path = "\$HOME/\$USER"
        check(formatMessage(path) == Formatted(path, emptyList()))
        for ((input, expected) in listOf(
            "花了 \$5，结果是\$x^2\$" to "\$x^2\$",
            "花费\$5，\$x^2\$" to "\$x^2\$",
            "花费\$5。\$x^2\$" to "\$x^2\$",
            "花费\$5，角度是\$(x+1)\$" to "\$(x+1)\$",
            "总计\$5：\$\\sqrt{2}\$" to "\$\\sqrt{2}\$",
            "Cost \$5 (\$x\$)" to "\$x\$",
            "这里有\$x\$个苹果" to "\$x\$",
            "\$HOME/\$USER and \$y\$" to "\$y\$",
        )) {
            val result = formatMessage(input)
            val style = result.styles.single()
            check(result.text == input && style.kind == Format.Math)
            check(result.text.substring(style.start, style.end) == expected)
        }
        val code = formatMessage("`\$x\$`\n\n```tex\n\\(z\\)\n```\n\n    \$\$a\$\$")
        check(code.styles.size == 3 && code.styles.all { it.kind == Format.Code }) { code }
        val resources = formatMessage("![photo](https://invalid.test/x) and [link](https://invalid.test/)")
        check(resources.text == "photo and link" && resources.styles.single().kind == Format.Link)
        check(formatMessage("<script>alert(1)</script>").text == "<script>alert(1)</script>")
        val large = "**bold**".repeat(3000)
        check(formatMessage(large) == Formatted(large, emptyList()))
        val extended = "a".repeat(2047) + "🌊" + "\r\n".repeat(250) + large
        val parts = rawParts(extended)
        check(largeMessage(extended) && largeMessage("\n".repeat(500)))
        check(parts.all { it.length <= 2049 && !it.last().isHighSurrogate() && it.last() != '\r' })
        check(parts.joinToString("") == extended)
        check(file.copy(text = extended).text == extended)
        check(formatMessage("\\\$5 and \\\$10").styles.isEmpty())
        check(formatMessage("\$\\unknown{a}\$").let { it.text == "\$\\unknown{a}\$" && it.styles.isEmpty() })
        val unsupported = "See \$\$\\unknown{a}\$\$ here"
        check(formatMessage(unsupported) == Formatted(unsupported, emptyList()))
        val nested = formatMessage("**\$\$x^2\$\$** next")
        check(nested.text == "\$\$x^2\$\$\n next")
        check(nested.styles.single { it.kind == Format.Math }.end == nested.text.indexOf('\n'))
        check(formatMessage("a \$\$x\$\$ b").let {
            it.text == "a \n\$\$x\$\$\n b" && it.styles.single().start == 3
        })
        check(parseFormula("\\text{a\nb}", true) == null)
        check(parseFormula("\\sqrt[a\nb]{x}", true) == null)
        check(parseFormula("{".repeat(64) + "x" + "}".repeat(64), true) == null)
        check(parseFormula("\\frac{a}", false) == null)
        check(parseFormula("\\begin{matrix}a&b\\\\c\\end{matrix}", true) == null)
        check(parseFormula("x".repeat(1025), false) == null)

        fun typeset(source: String): Plot {
            val document = formatMessage(source)
            val formula = requireNotNull(document.styles.singleOrNull { it.kind == Format.Math }?.formula) { document }
            val box = formula.layout { it.length * .5f }
            check(box.width > 0f && box.above + box.below > 0f)
            return Plot().apply { box.draw(this, 0f, 0f, 1f) }
        }
        val fraction = typeset("\$\\frac{a}{b}\$")
        check(fraction.lines == 1 && fraction.y("a") < fraction.y("b"))
        val scripts = typeset("\\(x_i^2 + \\sqrt{\\pi}\\)")
        check(scripts.y("2") < scripts.y("x") && scripts.y("x") < scripts.y("i"))
        check(scripts.lines == 4 && scripts.x("π") > scripts.x("x"))
        val sum = typeset("\$\$\n\\sum_{i=1}^{n} x_i\n\$\$")
        check(sum.y("n") < sum.y("∑") && sum.y("∑") < sum.y("1"))
        val matrix = typeset("\\[\\begin{bmatrix}a&b\\\\c&d\\end{bmatrix}\\]")
        check(matrix.x("a") == matrix.x("c") && matrix.x("a") < matrix.x("b"))
        check(matrix.y("a") == matrix.y("b") && matrix.y("a") < matrix.y("c"))
    }

    private class Plot : MathInk {
        val positions = mutableMapOf<String, Pair<Float, Float>>()
        var lines = 0
        fun x(value: String) = positions.getValue(value).first
        fun y(value: String) = positions.getValue(value).second
        override fun text(value: String, x: Float, y: Float, em: Float, stretch: Float) {
            positions[value] = Pair(x, y)
        }
        override fun line(x: Float, y: Float, endX: Float, endY: Float, weight: Float) { lines++ }
    }
}
