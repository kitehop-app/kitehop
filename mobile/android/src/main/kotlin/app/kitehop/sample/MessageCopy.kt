package app.kitehop.sample

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.os.Build
import android.widget.Toast
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

private fun copied(context: Context, error: Int? = null) {
    // Android 13 and newer already show a system copy confirmation.
    if (error != null || Build.VERSION.SDK_INT < 33) {
        Toast.makeText(context, error ?: R.string.copied, Toast.LENGTH_SHORT).show()
    }
}

// Clipboard access and revision checks run on the main thread.
private var revision = 0L
private val images = Mutex()

internal fun copyText(context: Context, text: String): Boolean {
    revision++
    return try {
        val board = requireNotNull(context.getSystemService(ClipboardManager::class.java))
        board.setPrimaryClip(ClipData.newPlainText("KiteHop", text))
        RelayImageProvider.clear(context)
        copied(context)
        true
    } catch (_: Exception) {
        copied(context, R.string.copy_failed)
        false
    }
}

internal suspend fun copyImage(app: Context, files: Documents, record: Record, current: () -> Boolean) {
    if (!current()) return
    val ticket = ++revision
    var replaced = false
    val listener = ClipboardManager.OnPrimaryClipChangedListener { replaced = true }
    try {
        val board = requireNotNull(app.getSystemService(ClipboardManager::class.java))
        board.addPrimaryClipChangedListener(listener)
        try {
            images.withLock {
                if (replaced || ticket != revision || !current()) return
                val bytes = withContext(Dispatchers.IO) { files.clipboardImage(record) }
                if (replaced || ticket != revision || !current()) return
                RelayImageProvider.publish(app, board, requireNotNull(bytes))
                copied(app)
            }
        } finally {
            board.removePrimaryClipChangedListener(listener)
        }
    } catch (cancel: CancellationException) {
        throw cancel
    } catch (_: Exception) {
        if (!replaced && ticket == revision && current()) copied(app, R.string.copy_image_failed)
    }
}

@Composable
internal fun MessageMenu(model: SampleModel, room: Room, item: Record, info: FileInfo?,
                         expanded: Boolean, dismiss: () -> Unit, select: (() -> Unit)? = null) {
    val context = LocalContext.current
    DropdownMenu(expanded, dismiss, modifier = Modifier.widthIn(min = 172.dp),
        shape = RoundedCornerShape(18.dp), containerColor = palette.surfaceContainer) {
        val kind = item.copyKind
        val label = when (kind) {
            CopyKind.Source -> R.string.copy
            CopyKind.Picture -> R.string.copy_image
            CopyKind.Filename -> R.string.copy_filename
        }
        DropdownMenuItem(text = { Text(stringResource(label)) }, leadingIcon = { Mark(Glyph.Copy, 20) },
            enabled = item.canCopy(info, model.copying), onClick = {
                dismiss()
                when (kind) {
                    CopyKind.Source -> copyText(context, item.text)
                    CopyKind.Filename -> copyText(context, item.file)
                    CopyKind.Picture -> if ((info?.size ?: Long.MAX_VALUE) !in 1L..MAX_PNG.toLong()) {
                        copied(context, R.string.copy_image_failed)
                    } else {
                        model.copyPicture(item, room)
                    }
                }
            })
        if (kind == CopyKind.Source && select != null) {
            DropdownMenuItem(text = { Text(stringResource(R.string.select_text)) },
                leadingIcon = { Mark(Glyph.Select, 20) }, onClick = { dismiss(); select() })
        }
    }
}
