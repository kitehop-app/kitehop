package app.kitehop.sample

// Geometry is expressed in em relative to a common baseline. The same
// layout runs against Android font metrics and the host test renderer.
internal interface MathInk {
    fun text(value: String, x: Float, y: Float, em: Float, stretch: Float = 1f)
    fun line(x: Float, y: Float, endX: Float, endY: Float, weight: Float)
}

internal class MathBox(
    val width: Float,
    val above: Float,
    val below: Float,
    val draw: (MathInk, Float, Float, Float) -> Unit,
)

internal fun interface Formula {
    fun layout(measure: (String) -> Float): MathBox
}

private fun literal(value: String, size: Float = 1f) = Formula { measure ->
    MathBox(measure(value) * size, .86f * size, .26f * size) { ink, x, y, em ->
        ink.text(value, x, y, em * size)
    }
}

// Each child is laid out once. Drawing translates and scales its coordinates,
// without re-measuring fractions and scripts on every frame.
private class Layout {
    private val layers = mutableListOf<(MathInk, Float, Float, Float) -> Unit>()
    private var width = 0f
    private var above = 0f
    private var below = 0f

    fun place(child: MathBox, dx: Float, dy: Float = 0f, factor: Float = 1f) {
        width = maxOf(width, dx + factor * child.width)
        above = maxOf(above, factor * child.above - dy)
        below = maxOf(below, factor * child.below + dy)
        layers.add { ink, x, y, em -> child.draw(ink, x + dx * em, y + dy * em, factor * em) }
    }

    fun line(a: Float, b: Float, c: Float, d: Float) {
        width = maxOf(width, a, c)
        above = maxOf(above, -b, -d)
        below = maxOf(below, b, d)
        layers.add { ink, x, y, em ->
            ink.line(x + a * em, y + b * em, x + c * em, y + d * em, .055f * em)
        }
    }

    fun row(parts: List<MathBox>) {
        parts.forEach { place(it, width) }
    }

    fun fraction(a: MathBox, b: MathBox, scale: Float) {
        val w = maxOf(a.width, b.width) * scale + .36f
        place(a, (w - a.width * scale) / 2, -.38f - a.below * scale, scale)
        line(.05f, -.26f, w - .05f, -.26f)
        place(b, (w - b.width * scale) / 2, -.14f + b.above * scale, scale)
    }

    fun root(a: MathBox, index: MathBox?) {
        val offset = (index?.width ?: 0f) * .45f
        val top = -a.above - .08f
        if (index != null) place(index, 0f, -.42f, .45f)
        line(offset, -.18f, offset + .14f, -.25f)
        line(offset + .14f, -.25f, offset + .33f, a.below)
        line(offset + .33f, a.below, offset + .58f, top)
        line(offset + .58f, top, offset + .69f + a.width, top)
        place(a, offset + .64f)
    }

    fun scripts(base: MathBox, sub: MathBox?, sup: MathBox?, limits: Boolean) {
        val f = .68f
        if (limits) {
            val w = maxOf(base.width, (sub?.width ?: 0f) * f, (sup?.width ?: 0f) * f)
            place(base, (w - base.width) / 2)
            if (sup != null) place(sup, (w - sup.width * f) / 2, -base.above - sup.below * f, f)
            if (sub != null) place(sub, (w - sub.width * f) / 2, base.below + sub.above * f, f)
        } else {
            place(base, 0f)
            if (sup != null) place(sup, base.width + .04f, -base.above * .56f - sup.below * f, f)
            if (sub != null) place(sub, base.width + .04f, sub.above * f - .19f + base.below * .55f, f)
        }
    }

    fun matrix(rows: List<List<MathBox>>, brackets: String) {
        val widths = rows.first().indices.map { i -> rows.maxOf { it[i].width } }
        val heights = rows.map { row -> row.maxOf { it.above } + row.maxOf { it.below } }
        val height = heights.sum() + .14f * (rows.size - 1)
        val inset = if (brackets.isEmpty()) 0f else .53f
        var y = -height / 2 - .25f
        for ((i, row) in rows.withIndex()) {
            var x = inset
            val baseline = y + row.maxOf { it.above }
            for ((j, cell) in row.withIndex()) {
                place(cell, x + (widths[j] - cell.width) / 2, baseline)
                x += widths[j] + .52f
            }
            y += heights[i] + .14f
        }
        if (brackets.isNotEmpty()) {
            val right = inset + widths.sum() + .52f * (widths.size - 1) + .08f
            width = right + if (brackets.length == 2) inset else 0f
            layers.add { ink, x, baseline, em ->
                val origin = baseline + (height * .3f - .25f) * em
                ink.text(brackets[0].toString(), x, origin, em, height)
                if (brackets.length == 2) ink.text(brackets[1].toString(), x + right * em, origin, em, height)
            }
        }
    }

    fun finish() = MathBox(width, above, below) { ink, x, y, em ->
        layers.forEach { it(ink, x, y, em) }
    }
}

private val symbols = mapOf(
    "alpha" to "α", "beta" to "β", "gamma" to "γ", "delta" to "δ", "epsilon" to "ε", "varepsilon" to "ϵ",
    "zeta" to "ζ", "eta" to "η", "theta" to "θ", "iota" to "ι", "kappa" to "κ", "lambda" to "λ",
    "mu" to "μ", "nu" to "ν", "xi" to "ξ", "omicron" to "ο", "pi" to "π", "rho" to "ρ", "sigma" to "σ",
    "tau" to "τ", "upsilon" to "υ", "phi" to "φ", "varphi" to "ϕ", "chi" to "χ", "psi" to "ψ", "omega" to "ω",
    "Gamma" to "Γ", "Delta" to "Δ", "Theta" to "Θ", "Lambda" to "Λ", "Xi" to "Ξ", "Pi" to "Π",
    "Sigma" to "Σ", "Phi" to "Φ", "Psi" to "Ψ", "Omega" to "Ω", "sum" to "∑", "prod" to "∏", "int" to "∫",
    "infty" to "∞", "partial" to "∂", "nabla" to "∇", "cdot" to "·", "cdots" to "⋯", "ldots" to "…",
    "times" to "×", "div" to "÷", "pm" to "±", "to" to "→", "rightarrow" to "→", "Rightarrow" to "⇒",
    "neq" to "≠", "approx" to "≈", "leq" to "≤", "geq" to "≥", "le" to "≤", "ge" to "≥", "in" to "∈",
    "forall" to "∀", "exists" to "∃", "quad" to " ", "qquad" to "  ", "," to " ", ";" to " ",
    "{" to "{", "}" to "}", "%" to "%", "_" to "_", " " to " ", "!" to "",
)
private val functions = setOf("lim", "sin", "cos", "tan", "cot", "log", "ln", "exp", "min", "max", "det")
private val environments = mapOf(
    "matrix" to "", "bmatrix" to "[]", "pmatrix" to "()", "vmatrix" to "||",
    "Bmatrix" to "{}", "cases" to "{", "aligned" to "",
)

internal fun parseFormula(input: String, display: Boolean): Formula? = try {
    require(input.length in 1..1024)
    FormulaReader(input, display).parse()
} catch (_: IllegalArgumentException) {
    null
}

// Deliberately closed vocabulary: no expansion, I/O, style commands that
// alter the surrounding document, or evaluation of unknown commands.
private class FormulaReader(private val source: String, private val display: Boolean) {
    private var pos = 0
    private var count = 0

    private fun peek() = source.getOrNull(pos)
    private fun space() { while (peek()?.isWhitespace() == true) pos++ }
    private fun take(s: String): Boolean {
        if (!source.startsWith(s, pos)) return false
        pos += s.length
        return true
    }
    private fun name(): String {
        space()
        require(take("{"))
        val end = source.indexOf('}', pos)
        require(end > pos)
        return source.substring(pos, end).also { require(it.none(Char::isISOControl)); pos = end + 1 }
    }

    fun parse() = row(0).also { require(pos == source.length) }

    private fun row(depth: Int): Formula {
        val parts = mutableListOf<Formula>()
        space()
        while (pos < source.length && peek() != '}' && peek() != '&' &&
            !source.startsWith("\\\\", pos) && !source.startsWith("\\end{", pos)) {
            val limits = display && listOf("\\sum", "\\prod", "\\lim").any { source.startsWith(it, pos) }
            val base = atom(depth)
            var lower: Formula? = null
            var upper: Formula? = null
            space()
            while (peek() == '_' || peek() == '^') {
                if (take("_")) {
                    require(lower == null)
                    lower = atom(depth + 1)
                } else {
                    pos++
                    require(upper == null)
                    upper = atom(depth + 1)
                }
                space()
            }
            parts += if (lower == null && upper == null) base else Formula { width ->
                Layout().apply { scripts(base.layout(width), lower?.layout(width), upper?.layout(width), limits) }.finish()
            }
        }
        require(parts.isNotEmpty())
        return Formula { width -> Layout().apply { row(parts.map { it.layout(width) }) }.finish() }
    }

    private fun atom(depth: Int): Formula {
        require(depth <= 18 && ++count <= 256)
        space()
        if (take("{")) return row(depth + 1).also { require(take("}")) }
        if (!take("\\")) {
            val ch = requireNotNull(peek())
            require(ch !in "^_}&$" && !ch.isISOControl() && !ch.isSurrogate())
            pos++
            return literal(if (ch == '-') "−" else ch.toString())
        }
        val start = pos
        while (peek()?.isLetter() == true) pos++
        if (pos == start) {
            require(pos < source.length)
            pos++
        }
        val command = source.substring(start, pos)
        return when (command) {
            "frac", "tfrac", "dfrac" -> {
                val a = atom(depth + 1)
                val b = atom(depth + 1)
                val scale = if (command == "dfrac" || display && command != "tfrac") 1f else .83f
                Formula { width -> Layout().apply { fraction(a.layout(width), b.layout(width), scale) }.finish() }
            }
            "sqrt" -> {
                val index = if (take("[")) {
                    val end = source.indexOf(']', pos)
                    require(end - pos in 1..3)
                    val index = source.substring(pos, end)
                    require(index.none(Char::isISOControl))
                    pos = end + 1
                    literal(index)
                } else null
                val radicand = atom(depth + 1)
                Formula { width -> Layout().apply { root(radicand.layout(width), index?.layout(width)) }.finish() }
            }
            "begin" -> matrix(depth + 1)
            "left", "right", "mathrm", "mathit", "mathbf" -> atom(depth + 1)
            "text", "operatorname" -> literal(name())
            in functions -> literal(command)
            else -> literal(requireNotNull(symbols[command]),
                if (display && command in setOf("sum", "prod", "int")) 1.3f else 1f)
        }
    }

    private fun matrix(depth: Int): Formula {
        val name = name()
        val brackets = requireNotNull(environments[name])
        val rows = mutableListOf<List<Formula>>()
        do {
            val cells = mutableListOf<Formula>()
            do {
                require(cells.size < 8)
                cells += row(depth)
            } while (take("&"))
            require(rows.size < 8 && (rows.isEmpty() || rows.first().size == cells.size))
            rows += cells
            space()
        } while (take("\\\\"))
        require(take("\\end{" + name + "}"))
        return Formula { width -> Layout().apply {
            matrix(rows.map { r -> r.map { it.layout(width) } }, brackets)
        }.finish() }
    }
}
