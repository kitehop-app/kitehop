package app.kitehop.sample

import android.content.ContentProvider
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.database.MatrixCursor
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.provider.OpenableColumns
import java.io.FileNotFoundException
import java.util.UUID

// A pasted image must still be readable after the user switches apps.
// Keep a single read-only item alive in this process, never a cache file.
class RelayImageProvider : ContentProvider() {
    companion object {
        private data class Image(val uri: Uri, val bytes: ByteArray)
        @Volatile private var latest: Image? = null

        internal fun replace(context: Context, bytes: ByteArray): Uri {
            require(bytes.size in 1..MAX_PNG)
            clear(context)
            val uri = Uri.Builder().scheme("content").authority(context.packageName + ".relay")
                .appendPath("image").appendPath(UUID.randomUUID().toString()).build()
            latest = Image(uri, bytes)
            return uri
        }

        internal fun clear(context: Context) {
            val old = latest ?: return
            latest = null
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
