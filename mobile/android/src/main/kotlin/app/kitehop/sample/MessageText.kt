package app.kitehop.sample

import android.content.Context
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.Typeface
import android.text.Layout
import android.text.Spannable
import android.text.SpannableStringBuilder
import android.text.TextUtils
import android.text.style.*
import android.util.TypedValue
import android.view.GestureDetector
import android.view.MotionEvent
import android.view.ViewGroup
import android.view.textclassifier.TextClassifier
import android.widget.TextView
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.runtime.*
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlin.math.ceil

@Composable
internal fun MessageText(source: String, color: Color, open: (() -> Unit)? = null) {
    if (source.isEmpty()) return
    val fontSize = with(LocalDensity.current) { 16.sp.toPx() }
    val foreground = color.toArgb()
    if (remember(source) { largeMessage(source) }) {
        if (open != null) {
            val excerpt = remember(source) {
                if (source.length > 4096) source.take(4096).trimEnd { it.isHighSurrogate() } + "…" else source
            }
            NativeText(excerpt, foreground, fontSize, open)
        } else {
            val parts = remember(source) { rawParts(source) }
            LazyColumn(Modifier.fillMaxWidth().heightIn(max = 340.dp)) {
                items(parts.size) { index -> NativeText(parts[index], foreground, fontSize, null) }
            }
        }
        return
    }
    BoxWithConstraints {
        val width = constraints.maxWidth
        val codeColor = color.copy(alpha = .12f).toArgb()
        key(source, width, fontSize, foreground) {
            val body by produceState<CharSequence>(source) {
                value = withContext(Dispatchers.Default) {
                    try {
                        formatMessage(source).styled(width, fontSize, foreground, codeColor)
                    } catch (_: Exception) {
                        source
                    }
                }
            }
            NativeText(body, foreground, fontSize, open)
        }
    }
}

@Composable
private fun NativeText(body: CharSequence, foreground: Int, fontSize: Float, open: (() -> Unit)?) {
    val click = rememberUpdatedState(open)
    AndroidView(factory = { context ->
        SelectableMessage(context, if (open == null) null else ({ click.value?.invoke() })).apply {
            layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT)
            if (open != null) {
                maxLines = 20
                ellipsize = TextUtils.TruncateAt.END
            }
        }
    }, update = { view ->
        view.setTextSize(TypedValue.COMPLEX_UNIT_PX, fontSize)
        view.setTextColor(foreground)
        if (view.tag !== body) {
            view.setText(body, TextView.BufferType.SPANNABLE)
            view.tag = body
        }
    })
}

private class SelectableMessage(context: Context, open: (() -> Unit)?) : TextView(context) {
    // TextView may consume the first click for focus and clear its selection
    // before a posted click listener runs. Observe confirmed taps separately.
    private val tap = MessageTap()
    private val gestures = open?.let {
        GestureDetector(context, object : GestureDetector.SimpleOnGestureListener() {
            override fun onDown(event: MotionEvent) = true
            override fun onSingleTapConfirmed(event: MotionEvent): Boolean {
                if (!tap.confirm(event.downTime, hasSelection()) || !isAttachedToWindow || !hasWindowFocus()) return false
                open()
                return true
            }
        })
    }

    override fun onTouchEvent(event: MotionEvent): Boolean {
        if (event.actionMasked == MotionEvent.ACTION_DOWN) tap.down(event.downTime, hasSelection())
        if (event.actionMasked == MotionEvent.ACTION_CANCEL) tap.cancel()
        val handled = super.onTouchEvent(event)
        gestures?.onTouchEvent(event)
        return handled || gestures != null
    }

    override fun onDetachedFromWindow() {
        tap.cancel()
        super.onDetachedFromWindow()
    }

    init {
        setTextIsSelectable(true)
        setTextClassifier(TextClassifier.NO_OP)
        includeFontPadding = false
        setLineSpacing(0f, 1.08f)
    }

    override fun onTextContextMenuItem(id: Int): Boolean {
        if (id != android.R.id.copy) return super.onTextContextMenuItem(id)
        val part = selectedText(text, selectionStart, selectionEnd) ?: return false
        if (copyText(context, part)) clearFocus()
        return true
    }
}

internal fun Formatted.styled(width: Int, size: Float, foreground: Int, code: Int): CharSequence {
    if (styles.isEmpty()) return text
    val result = SpannableStringBuilder(text)
    val measure = Paint(Paint.ANTI_ALIAS_FLAG).apply { typeface = Typeface.SERIF; textSize = 100f }
    for (style in styles) {
        fun applySpan(span: Any) {
            result.setSpan(span, style.start, style.end, Spannable.SPAN_EXCLUSIVE_EXCLUSIVE)
        }
        when (style.kind) {
            Format.Strong -> applySpan(StyleSpan(Typeface.BOLD))
            Format.Emphasis -> applySpan(StyleSpan(Typeface.ITALIC))
            Format.Link -> applySpan(UnderlineSpan())
            Format.Quote -> applySpan(QuoteSpan(foreground))
            Format.Heading -> {
                applySpan(StyleSpan(Typeface.BOLD))
                applySpan(RelativeSizeSpan(1.5f - .08f * style.level))
            }
            Format.Code -> {
                applySpan(TypefaceSpan("monospace"))
                applySpan(BackgroundColorSpan(code))
            }
            Format.Math -> {
                val box = requireNotNull(style.formula).layout { measure.measureText(it) / measure.textSize }
                val display = style.level == 1
                val em = minOf(size * if (display) 1.1f else 1f, (width - 2f) / (box.width + .28f))
                // Leave the original TeX visible when there is not room to
                // draw it legibly. Never crop a denominator or an exponent.
                if (em < .7f * size || box.above + box.below > 14f) continue
                if (display) applySpan(AlignmentSpan.Standard(Layout.Alignment.ALIGN_CENTER))
                applySpan(FormulaSpan(box, em))
            }
        }
    }
    return result
}

private class FormulaSpan(private val box: MathBox, private val em: Float) : ReplacementSpan() {
    override fun getSize(paint: Paint, text: CharSequence, start: Int, end: Int, fm: Paint.FontMetricsInt?): Int {
        if (fm != null) {
            fm.ascent = -ceil((box.above + .12f) * em).toInt()
            fm.descent = ceil((box.below + .12f) * em).toInt()
            fm.top = fm.ascent
            fm.bottom = fm.descent
        }
        return ceil((box.width + .28f) * em).toInt()
    }

    override fun draw(canvas: Canvas, text: CharSequence, start: Int, end: Int,
                      x: Float, top: Int, y: Int, bottom: Int, paint: Paint) {
        val brush = Paint(paint).apply { typeface = Typeface.SERIF; isAntiAlias = true }
        val ink = object : MathInk {
            override fun text(value: String, x: Float, y: Float, em: Float, stretch: Float) {
                brush.textSize = em * stretch
                brush.textScaleX = 1f / stretch
                canvas.drawText(value, x, y, brush)
            }

            override fun line(x: Float, y: Float, endX: Float, endY: Float, weight: Float) {
                brush.strokeWidth = maxOf(1f, weight)
                canvas.drawLine(x, y, endX, endY, brush)
            }
        }
        box.draw(ink, x + .14f * em, y.toFloat(), em)
    }
}
