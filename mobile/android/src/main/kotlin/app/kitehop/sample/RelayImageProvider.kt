package app.kitehop.sample

import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.ContentProvider
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.database.MatrixCursor
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.os.PersistableBundle
import android.provider.OpenableColumns
import java.io.FileNotFoundException
import java.util.UUID

// A pasted image must still be readable after the user switches apps.
// Keep a single read-only item alive in this process, never a cache file.
class RelayImageProvider : ContentProvider() {
    companion object {
        private const val IMAGE_ID = "app.kitehop.image"
        private data class Image(val uri: Uri, val bytes: ByteArray, val token: ImageToken)
        @Volatile private var latest: Image? = null
        private var stopWatching: (() -> Unit)? = null

        internal fun manualContent(uri: Uri?, description: ClipDescription?): ByteArray? =
            latest?.takeIf { it.uri == uri && it.token.canRelay(description?.extras?.getString(IMAGE_ID)) }?.bytes

        // This observer belongs to the clipboard item, not to the optional
        // network session. Never read the clipboard body for cleanup.
        internal fun reconcile(context: Context, regainedFocus: Boolean = false) {
            val image = latest ?: return
            val board = context.getSystemService(ClipboardManager::class.java) ?: return
            val description = try { board.primaryClipDescription } catch (_: Exception) { return }
            if (image.token.superseded(description?.extras?.getString(IMAGE_ID), description != null || regainedFocus))
                clear(context)
        }

        internal fun publish(context: Context, board: ClipboardManager, bytes: ByteArray, incoming: PersistableBundle? = null) {
            require(bytes.size in 1..MAX_PNG)
            val app = context.applicationContext
            clear(app)
            val token = ImageToken(UUID.randomUUID().toString(), manual = incoming == null)
            val uri = Uri.Builder().scheme("content").authority(app.packageName + ".relay")
                .appendPath("image").appendPath(token.id).build()
            val clip = ClipData("KiteHop", arrayOf("image/png"), ClipData.Item(uri))
            clip.description.extras = (incoming ?: PersistableBundle()).apply {
                putString(IMAGE_ID, token.id)
                putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true)
            }
            latest = Image(uri, bytes, token)
            try {
                val listener = ClipboardManager.OnPrimaryClipChangedListener { reconcile(app) }
                board.addPrimaryClipChangedListener(listener)
                stopWatching = { board.removePrimaryClipChangedListener(listener) }
                board.setPrimaryClip(clip)
            } catch (e: Exception) {
                clear(app)
                throw e
            }
        }

        internal fun clear(context: Context) {
            val old = latest ?: return
            latest = null
            runCatching { stopWatching?.invoke() }
            stopWatching = null
            runCatching { context.revokeUriPermission(old.uri, Intent.FLAG_GRANT_READ_URI_PERMISSION) }
        }
    }

    override fun onCreate() = true
    override fun getType(uri: Uri) = if (latest?.uri == uri) "image/png" else null

    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        val image = latest?.takeIf { it.uri == uri && mode == "r" } ?: throw FileNotFoundException()
        return openPipeHelper(uri, "image/png", null, image) { fd, _, _, _, data ->
            runCatching {
                ParcelFileDescriptor.AutoCloseOutputStream(fd).use {
                    if (data != null && latest === data) it.write(data.bytes)
                }
            }
        }
    }

    override fun query(uri: Uri, projection: Array<out String>?, selection: String?,
                       selectionArgs: Array<out String>?, sortOrder: String?): MatrixCursor? {
        val image = latest?.takeIf { it.uri == uri } ?: return null
        val fields = mapOf(OpenableColumns.DISPLAY_NAME to "KiteHop.png", OpenableColumns.SIZE to image.bytes.size)
        val keys = projection?.filter { it in fields } ?: fields.keys.toList()
        return MatrixCursor(keys.toTypedArray(), 1).apply { addRow(keys.map { fields[it] }) }
    }

    override fun insert(uri: Uri, values: ContentValues?) = throw UnsupportedOperationException()
    override fun update(uri: Uri, values: ContentValues?, selection: String?, selectionArgs: Array<out String>?) =
        throw UnsupportedOperationException()
    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?) =
        throw UnsupportedOperationException()
}
