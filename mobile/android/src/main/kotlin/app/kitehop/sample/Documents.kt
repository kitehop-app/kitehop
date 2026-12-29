package app.kitehop.sample

import android.content.Context
import android.graphics.BitmapFactory
import android.net.Uri
import android.provider.OpenableColumns
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.res.stringResource
import core.Device
import android.os.CancellationSignal
import android.os.Handler
import android.os.Looper
import android.util.LruCache
import java.util.concurrent.atomic.AtomicBoolean

internal data class Document(val room: String, val device: String, val record: Record? = null)
internal data class Selection(val document: Document, val uri: Uri)

internal fun Document.valid(library: Library): Boolean {
    val current = library.room(room) ?: return false
    return current.device == device && if (record == null) current.writable
        else current.available && record.room == room
}

// Keep the original room across the system picker, which can stop the activity
// and close the Go device. Never use whichever chat happens to be on screen.
@Composable
internal fun manageDocuments(model: SampleModel): (Document) -> Unit {
    val nav = model.nav
    fun selected(uri: Uri?) {
        val request = nav.picking
        nav.picking = null
        if (request != null && uri != null) nav.selectedFile = Selection(request, uri)
    }
    val save = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("*/*"), ::selected)
    val open = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument(), ::selected)
    val selection = nav.selectedFile
    val library = model.screen.library
    if (selection != null && library != null) {
        val request = selection.document
        val room = library.room(request.room)?.takeIf { request.valid(library) }
        val ready = !model.screen.busy && !model.transferring
        when {
            room == null -> LaunchedEffect(selection) { nav.selectedFile = null }
            request.record != null -> LaunchedEffect(selection, ready) { if (ready) model.transfer(selection) }
            else -> AlertDialog(onDismissRequest = { nav.selectedFile = null },
                title = { Text(stringResource(R.string.attach_to, room.title())) },
                text = { Text(stringResource(if (room.primary) R.string.all_scope else R.string.file_scope)) },
                dismissButton = { TextButton({ nav.selectedFile = null }) { Text(stringResource(R.string.cancel)) } },
                confirmButton = { TextButton({ model.transfer(selection) }, enabled = ready) {
                    Text(stringResource(R.string.send))
                } })
        }
    }
    return { request ->
        nav.picking = request
        try {
            if (request.record == null) open.launch(arrayOf("*/*")) else save.launch(request.record.file)
        } catch (_: android.content.ActivityNotFoundException) {
            nav.picking = null
            android.widget.Toast.makeText(model.getApplication<android.app.Application>(),
                R.string.no_picker, android.widget.Toast.LENGTH_LONG).show()
        }
    }
}

internal class Documents(private val app: Context, val peer: Device) : AutoCloseable {
    private var closed = false
    private val main = Handler(Looper.getMainLooper())
    private val files = TransferFiles(app.cacheDir)
    private val cancellation = CancellationSignal()
    private val cache = object : LruCache<String, ImageBitmap>(12 shl 20) {
        override fun sizeOf(key: String, value: ImageBitmap) = value.width * value.height * 4
    }
    private var visible = emptySet<String>()

    fun retain(library: Library) {
        visible = library.rooms.filter { it.available }.mapTo(hashSetOf()) { it.id }
        for (key in cache.snapshot().keys) if (key.substringBefore('/') !in visible) cache.remove(key)
    }

    fun transfer(selection: Selection, done: (Boolean) -> Unit) {
        files.uploads.execute {
            val ok = runCatching { copyDocument(selection) }.isSuccess
            main.post { done(ok) }
        }
    }

    private fun copyDocument(selection: Selection) = files.staged { file ->
        val uri = selection.uri
        require(uri.scheme == "content")
        val room = selection.document.room
        val record = selection.document.record
        val resolver = app.contentResolver
        files.checkActive()
        if (record != null) {
            check(record.room == room)
            peer.exportFile(room, record.id, file.absolutePath)
            files.checkActive()
            requireNotNull(resolver.openAssetFileDescriptor(uri, "wt", cancellation)).use { fd ->
                fd.createOutputStream().use { out -> file.inputStream().use { files.copy(it, out) } }
            }
        } else {
            val name = resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null, cancellation)?.use {
                if (it.moveToFirst()) it.getString(0) else null
            }?.let(::fileLabel).orEmpty().ifBlank { "attachment" }
            files.checkActive()
            requireNotNull(resolver.openAssetFileDescriptor(uri, "r", cancellation)).use { fd ->
                files.checkActive()
                fd.createInputStream().use { input ->
                    file.outputStream().use { out ->
                        files.copy(input, out, minOf(20_000_000_000L, file.usableSpace / 2))
                    }
                }
            }
            files.checkActive()
            peer.sendFile(room, file.absolutePath, name, "")
        }
        Unit
    }

    // Export the verified original, not the downsampled chat preview.
    fun clipboardImage(record: Record): ByteArray? = files.staged { file ->
        files.checkActive()
        peer.exportFile(record.room, record.id, file.absolutePath)
        files.checkActive()
        require(file.length() in 1L..MAX_PNG.toLong())
        try {
            clipboardPng(file.readBytes())
        } catch (_: OutOfMemoryError) {
            null // The decoder may exceed the remaining heap even within the pixel limit.
        }
    }

    fun preview(record: Record, pixels: Int, show: (ImageBitmap?) -> Unit): Runnable {
        val key = record.key + "/" + pixels
        val canceled = AtomicBoolean()
        val task = files.previews.submit {
            val image = runCatching {
                files.checkActive()
                cache.get(key) ?: picture(record, pixels)
            }.getOrNull()
            main.post {
                if (!closed && !canceled.get() && record.room in visible) {
                    if (image != null) cache.put(key, image)
                    show(image)
                }
            }
        }
        return Runnable {
            canceled.set(true)
            task.cancel(true)
        }
    }

    private fun picture(record: Record, pixels: Int): ImageBitmap? = files.staged { file ->
        peer.exportFile(record.room, record.id, file.absolutePath)
        files.checkActive()
        val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeFile(file.path, options)
        if (options.outWidth !in 1..65536 || options.outHeight !in 1..65536) return@staged null
        options.inSampleSize = 1
        while (maxOf(options.outWidth, options.outHeight) / options.inSampleSize > pixels)
            options.inSampleSize *= 2
        options.inJustDecodeBounds = false
        files.checkActive()
        BitmapFactory.decodeFile(file.path, options)?.asImageBitmap()
    }

    override fun close() {
        closed = true
        files.close()
        cache.evictAll()
        // Provider cancellation can itself involve a slow Binder call.
        Thread({
            runCatching { TransferFiles.clean(app.cacheDir) }
            runCatching { cancellation.cancel() }
        }, "KiteHop-document-close").start()
    }
}
