package app.kitehop.sample

import android.content.Context
import android.content.res.Configuration
import android.os.Build
import android.util.TypedValue
import androidx.compose.material3.ColorScheme
import androidx.compose.material3.surfaceColorAtElevation
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.unit.dp

internal object ThemeTest {
    private fun readable(a: Color, b: Color, minimum: Float = 4.5f) {
        val x = a.luminance()
        val y = b.luminance()
        val ratio = (maxOf(x, y) + .05f) / (minOf(x, y) + .05f)
        check(ratio >= minimum) { "Contrast $ratio below $minimum for $a on $b" }
    }

    private fun launchTheme(context: Context, dark: Boolean, scheme: ColorScheme) {
        val config = Configuration(context.resources.configuration)
        val night = if (dark) Configuration.UI_MODE_NIGHT_YES else Configuration.UI_MODE_NIGHT_NO
        config.uiMode = (config.uiMode and Configuration.UI_MODE_NIGHT_MASK.inv()) or night
        val resources = context.createConfigurationContext(config).resources
        val theme = resources.newTheme().apply { applyStyle(R.style.Theme_KiteHop, true) }
        fun expect(attr: Int, expected: Any) {
            val value = TypedValue()
            check(theme.resolveAttribute(attr, value, true)) { "Missing ${resources.getResourceName(attr)}" }
            val actual: Any = if (value.type == TypedValue.TYPE_INT_BOOLEAN) value.data != 0 else value.data
            check(actual == expected) {
                "dark=$dark: ${resources.getResourceName(attr)} expected $expected, got $value"
            }
        }
        val canvas = scheme.surface.toArgb()
        expect(android.R.attr.colorBackground, canvas)
        expect(android.R.attr.windowBackground, canvas)
        expect(android.R.attr.statusBarColor, canvas)
        expect(android.R.attr.colorAccent, scheme.primary.toArgb())
        expect(android.R.attr.windowLightStatusBar, !dark)
        if (Build.VERSION.SDK_INT >= 27) {
            expect(android.R.attr.navigationBarColor, canvas)
            expect(android.R.attr.windowLightNavigationBar, !dark)
        } else {
            expect(android.R.attr.navigationBarColor, 0xff191919.toInt())
        }
    }

    fun verify(context: Context) {
        for (dark in listOf(false, true)) {
            val scheme = colors(dark)
            launchTheme(context, dark, scheme)
            check(scheme.background == scheme.surface)
            check(scheme.surfaceColorAtElevation(8.dp).toArgb() == scheme.surface.toArgb())
            val surfaces = listOf(scheme.surface, scheme.surfaceDim, scheme.surfaceBright,
                scheme.surfaceContainerLowest, scheme.surfaceContainerLow, scheme.surfaceContainer,
                scheme.surfaceContainerHigh, scheme.surfaceContainerHighest, scheme.surfaceVariant,
                scheme.primaryContainer, scheme.secondaryContainer, scheme.tertiaryContainer,
                scheme.onSurface, scheme.onSurfaceVariant, scheme.outlineVariant, outgoingBubble(dark))
            for (color in surfaces) {
                check(color.red == color.green && color.green == color.blue) { "Tinted surface: $color" }
            }
            for (surface in listOf(scheme.surface, scheme.surfaceContainer, scheme.surfaceContainerHigh)) {
                readable(scheme.onSurface, surface)
                readable(scheme.onSurfaceVariant, surface)
                readable(scheme.primary, surface)
            }
            val tab = scheme.activeTab(dark)
            check(tab != scheme.surfaceContainerHigh) { "Tab matches its bar" }
            check(scheme.primaryContainer != scheme.surface && scheme.primaryContainer != scheme.surfaceContainer) {
                "Selected filter matches its background"
            }
            readable(scheme.primary, tab)
            readable(scheme.onPrimaryContainer, scheme.primaryContainer)
            readable(scheme.onPrimary, scheme.primary)
            readable(Color.White, outgoingBubble(dark))
            readable(Color.White, checkedTrack(dark), 3f)
            readable(checkedTrack(dark), scheme.surfaceContainer, 3f)
            for (accent in listOf(scheme.primary, scheme.onPrimaryContainer, checkedTrack(dark))) {
                check(accent.blue > maxOf(accent.red, accent.green)) { "Missing blue accent: $accent" }
            }
        }
    }
}
