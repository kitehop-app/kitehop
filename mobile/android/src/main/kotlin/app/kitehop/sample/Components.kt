package app.kitehop.sample

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.*
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.graphics.vector.PathParser
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

internal val palette @Composable get() = MaterialTheme.colorScheme
internal val muted @Composable get() = palette.onSurfaceVariant
internal val night @Composable get() = palette.surface.luminance() < .4f

internal fun colors(dark: Boolean): ColorScheme {
    val defaults = if (dark) darkColorScheme() else lightColorScheme()
    val canvas = if (dark) Color(0xff191919) else Color(0xfff8f8f8)
    val panel = if (dark) Color(0xff242424) else Color.White
    val field = if (dark) Color(0xff2d2d2d) else Color(0xffededed)
    val raised = if (dark) Color(0xff393939) else Color(0xffe3e3e3)
    val ink = if (dark) Color(0xfff4f4f4) else Color(0xff202020)
    val hint = if (dark) Color(0xffadadad) else Color(0xff626262)
    val accent = if (dark) Color(0xff6fa0ff) else Color(0xff265ce0)
    val onAccent = if (dark) canvas else Color.White
    return defaults.copy(
        primary = accent, onPrimary = onAccent,
        primaryContainer = field, onPrimaryContainer = if (dark) accent else Color(0xff2455c5),
        secondary = accent, onSecondary = onAccent, secondaryContainer = field, onSecondaryContainer = ink,
        tertiary = accent, onTertiary = onAccent, tertiaryContainer = field, onTertiaryContainer = ink,
        background = canvas, onBackground = ink, surface = canvas, onSurface = ink,
        surfaceVariant = raised, onSurfaceVariant = hint,
        surfaceDim = if (dark) canvas else raised, surfaceBright = if (dark) raised else panel,
        surfaceContainerLowest = if (dark) Color(0xff121212) else panel,
        surfaceContainerLow = panel, surfaceContainer = panel, surfaceContainerHigh = field,
        surfaceContainerHighest = raised,
        // Material changes tint alpha with elevation. Match the underlying canvas.
        surfaceTint = canvas, outline = hint,
        outlineVariant = if (dark) Color(0xff404040) else Color(0xffdedede),
        inverseSurface = ink, inverseOnSurface = canvas,
        inversePrimary = if (dark) Color(0xff2455c5) else Color(0xff91b5ff),
    )
}

internal fun ColorScheme.activeTab(dark: Boolean) = if (dark) surface else surfaceContainer
internal fun checkedTrack(dark: Boolean) = if (dark) Color(0xff4277ec) else Color(0xff2f66ee)
internal fun outgoingBubble(dark: Boolean) = if (dark) Color(0xff464646) else Color(0xff292929)

internal enum class Glyph(val path: String) {
    Messages("M6 20L3 22L4 17C-1 10 4 3 12 3C25 3 25 20 12 20H6M8 12h.1M12 12h.1M16 12h.1"),
    Devices("M11 16H2V4H19V7M6 19h5M8 16v3M14 10h8v12h-8z"),
    Settings("M9 5L10 2H14L15 5L18 6L20 6L22 10L20 12L22 15L20 19L17 18L15 20L14 22H10L9 20L6 18L4 19L2 15L4 12L2 10L4 6L7 6ZM8.5 12a3.5 3.5 0 1 0 7 0a3.5 3.5 0 1 0-7 0"),
    Home("M2 11L12 3L22 11V21H15V14H9V21H2Z"),
    Work("M2 7H22V21H2ZM8 7V3H16V7M2 11L12 14L22 11M12 13V15"),
    Study("M1 9L12 4L23 9L12 14ZM5 11V17Q12 22 19 17V11M22 10V16"),
    Heart("M12 21L3 12C-2 5 7 0 12 7C17 0 26 5 21 12Z"),
    Star("M12 2L15 9L22 10L17 15L18 22L12 18L6 22L7 15L2 10L9 9Z"),
    Folder("M3 6a2 2 0 0 1 2-2h5l2 3h7a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z M3 10h18"),
    Travel("M3 10l7 1 7-7c3-3 6-1 3 3l-7 7 1 7-2 1-3-6-5 1-1-1 2-3-4-2z"),
    Camera("M3 7h4l2-3h6l2 3h4v13H3zM16 13a4 4 0 1 1-8 0 4 4 0 0 1 8 0z"),
    Game("M7 6h10q3 0 4 6l1 5q0 4-3 2l-4-4H9l-4 4q-3 2-3-2l1-5q1-6 4-6zM8 9v4m-2-2h4m5 1h.2m2-2h.2"),
    Coffee("M4 7h13v6c0 8-13 8-13 0zM17 8h2a3 3 0 0 1 0 6h-2M3 21h16M7 2v2m4-2v2m4-2v2"),
    Book("M12 6q-4-3-10-2v15q5-1 10 2 5-3 10-2V4q-6-1-10 2v15"),
    Rocket("M7 14C10 6 16 3 21 3c0 5-3 11-11 14zM8 12H3l3-5h5m1 9v5l5-3v-5M7 17q-3 0-4 4 4-1 4-4M17 9a2 2 0 1 1-4 0 2 2 0 1 1 4 0"),
    Phone("M7 2H17Q19 2 19 4V20Q19 22 17 22H7Q5 22 5 20V4Q5 2 7 2ZM11 19H13"),
    Computer("M4 5H20V17H4ZM1 17H23L20 20H4Z"),
    Plus("M12 4V20M4 12H20"),
    Search("M3 10a7 7 0 1 0 14 0a7 7 0 1 0-14 0M15 15L21 21"),
    Pin("M8 12L14 6L13 3L15 2L22 9L21 11L18 10L12 16L12 20L4 12ZM8 16L3 21"),
    Next("M9 5L16 12L9 19"),
    Back("M15 5L8 12L15 19"),
    Send("M12 21V3M4 11L12 3L20 11"),
    Close("M5 5L19 19M19 5L5 19"),
    Attach("M18 11L10 19C5 24 -2 17 3 12L12 3C17 -1 24 5 19 10L10 17C7 20 4 16 7 13L15 5"),
    More("M5 12h.5M12 12h.5M19 12h.5"),
    Select("M4 3h4M6 3v14a2 2 0 1 1-2 2M20 21h-4M18 21V7a2 2 0 1 1 2-2M10 9h4M10 13h4"),
    Copy("M9 8H21V21H9ZM5 16H3V3H15V5"),
    Edit("M3 21L4 16L17 3Q18 2 19 3L21 5Q22 6 21 7L8 20ZM15 5L19 9"),
    File("M5 2H14L20 8V22H5ZM14 2V8H20M9 13H16M9 17H14"),
    Media("M2 4H22V20H2ZM2 17L8 10L14 16L18 12L22 17M15 9h.1"),
    Music("M10 17V6L20 4V15M10 17a3 3 0 1 0 -6 0a3 3 0 1 0 6 0M20 15a3 3 0 1 0-6 0a3 3 0 1 0 6 0"),
    Link("M9 8L12 5C18 -1 25 6 19 12L16 15M8 9L5 12C-1 18 6 25 12 19L15 16M8 16L16 8"),
    Calendar("M3 5H21V21H3ZM3 10H21M7 3V7M17 3V7"),
    Lock("M5 10H19V22H5ZM8 10V7A4 4 0 0 1 16 7V10M12 15V17"),
    Relay("M3 7H21L16 2M21 17H3L8 22"),
    Bell("M5 10A7 7 0 0 1 19 10V14L21 17H3L5 14ZM10 20Q12 23 14 20"),
    Moon("M20 16A9 9 0 1 1 9 4Q5 16 20 16Z"),
    Info("M2 12a10 10 0 1 0 20 0a10 10 0 1 0-20 0M12 11V17M12 7h.1"),
}

@Composable
internal fun Mark(icon: Glyph, size: Int = 23, tint: Color = palette.onSurface, label: String? = null) {
    val path = remember(icon) { PathParser().parsePathString(icon.path).toPath() }
    Canvas(Modifier.size(size.dp).semantics { if (label != null) contentDescription = label }) {
        scale(this.size.width / 24f, pivot = Offset.Zero) {
            drawPath(path, tint, style = Stroke(1.8f, cap = StrokeCap.Round, join = StrokeJoin.Round))
        }
    }
}

@Composable
internal fun Action(icon: Glyph, label: Int, enabled: Boolean = true, filled: Boolean = false,
                    onClick: () -> Unit) {
    IconButton(onClick, enabled = enabled) {
        if (filled) Box(Modifier.background(palette.surfaceContainerHigh, CircleShape).padding(10.dp)) {
            Mark(icon, tint = palette.primary, label = stringResource(label))
        } else Mark(icon, label = stringResource(label))
    }
}

@Composable
internal fun PageTitle(title: Int, addLabel: Int? = null, add: () -> Unit = {}) {
    Row(Modifier.fillMaxWidth().padding(vertical = 10.dp).heightIn(min = 48.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Text(stringResource(title), Modifier.weight(1f), fontWeight = FontWeight.Bold, fontSize = 30.sp)
        if (addLabel != null) Action(Glyph.Plus, addLabel, filled = true, onClick = add)
    }
}

@Composable
internal fun Header(title: String, back: () -> Unit, detail: String? = null, open: (() -> Unit)? = null,
                    controls: @Composable RowScope.() -> Unit = {}) {
    Row(Modifier.fillMaxWidth().heightIn(min = 62.dp), verticalAlignment = Alignment.CenterVertically) {
        Action(Glyph.Back, R.string.back, onClick = back)
        Column(Modifier.weight(1f).then(if (open != null) Modifier.clickable(onClick = open) else Modifier),
            horizontalAlignment = Alignment.CenterHorizontally) {
            Text(title, fontSize = 17.sp, fontWeight = FontWeight.SemiBold,
                maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (detail != null) Hint(detail)
        }
        Row(Modifier.widthIn(min = 48.dp), content = controls)
    }
}

@Composable
internal fun Section(label: Int) {
    Text(stringResource(label), Modifier.padding(start = 2.dp, top = 22.dp, bottom = 9.dp),
        color = muted, fontSize = 13.sp, fontWeight = FontWeight.Medium)
}

@Composable
internal fun Panel(content: @Composable ColumnScope.() -> Unit) {
    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(palette.surfaceContainer),
        content = content)
}

@Composable
internal fun Scroll(content: @Composable ColumnScope.() -> Unit) {
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(bottom = 18.dp),
        content = content)
}

@Composable
internal fun Hint(label: String, modifier: Modifier = Modifier) {
    Text(label, modifier, color = muted, fontSize = 13.sp, lineHeight = 19.sp)
}

@Composable
internal fun Entry(title: String, subtitle: String = "", note: String = "", onClick: (() -> Unit)? = null,
                   leading: @Composable () -> Unit = {}, end: (@Composable () -> Unit)? = null) {
    Row(Modifier.fillMaxWidth().then(if (onClick != null) Modifier.clickable(onClick = onClick) else Modifier)
        .heightIn(min = 58.dp).padding(horizontal = 14.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(11.dp)) {
        leading()
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Text(title, fontWeight = FontWeight.Medium, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (subtitle.isNotEmpty()) Text(subtitle, fontSize = 13.sp, color = muted,
                maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
        if (note.isNotEmpty()) Hint(note)
        if (end != null) end() else if (onClick != null) Mark(Glyph.Next, 14, muted)
    }
}

@Composable
internal fun DividerLine(indent: Int = 56) {
    HorizontalDivider(Modifier.padding(start = indent.dp, end = 12.dp), thickness = .6.dp)
}

@Composable
internal fun Primary(label: Int, enabled: Boolean = true, run: () -> Unit) {
    Button(run, Modifier.padding(vertical = 10.dp).fillMaxWidth().heightIn(min = 50.dp),
        enabled = enabled, shape = RoundedCornerShape(16.dp)) {
        Text(stringResource(label), fontSize = 16.sp, fontWeight = FontWeight.SemiBold)
    }
}

internal enum class Tab(val title: Int, val glyph: Glyph) {
    Messages(R.string.messages, Glyph.Messages), Devices(R.string.devices, Glyph.Devices),
    Settings(R.string.settings, Glyph.Settings),
}

@Composable
internal fun Tabs(current: Tab, switch: (Tab) -> Unit) {
    Surface(Modifier.padding(vertical = 8.dp), shape = CircleShape, shadowElevation = 8.dp,
        color = palette.surfaceContainerHigh, border = androidx.compose.foundation.BorderStroke(
            1.dp, palette.onSurface.copy(alpha = .14f))) {
        Row(Modifier.fillMaxWidth().padding(5.dp)) {
            for (tab in Tab.entries) {
                val active = current == tab
                val color = if (active) palette.primary else palette.onSurface
                Column(Modifier.weight(1f).clip(CircleShape)
                    .background(if (active) palette.activeTab(night) else Color.Transparent)
                    .semantics { selected = active }.clickable(role = Role.Tab) { switch(tab) }
                    .padding(vertical = 7.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                    Mark(tab.glyph, tint = color)
                    Text(stringResource(tab.title), fontSize = 11.sp, color = color, maxLines = 1)
                }
            }
        }
    }
}
