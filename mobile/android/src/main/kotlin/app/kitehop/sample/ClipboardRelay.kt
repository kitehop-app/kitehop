package app.kitehop.sample

import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import android.os.CancellationSignal
import android.os.Handler
import android.os.Looper
import android.os.PersistableBundle
import android.os.TransactionTooLargeException
import core.Device
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.io.OutputStream
import java.util.UUID
import java.util.concurrent.Executors
import java.util.concurrent.Future
import java.util.concurrent.ScheduledThreadPoolExecutor
import java.util.concurrent.TimeUnit

private const val MARKER = "app.kitehop.relay"
private val marker = UUID.randomUUID().toString()
// A single oversized clipboard item must not revoke the foreground lease.
internal inline fun <T> clipboardItem(block: () -> T): T? = try {
    block()
} catch (e: Exception) {
    if (e is TransactionTooLargeException || e.cause is TransactionTooLargeException) null else throw e
}

// Only the UI thread reads or replaces the Android clipboard. Keep Go calls
// ordered independently of image conversion and chat history queries.
internal class ClipboardRelay(private val app: Context, private val failed: () -> Unit) {
    private val main = Handler(Looper.getMainLooper())
    private val network = ScheduledThreadPoolExecutor(1)
    private var active: Session? = null

    fun bind(peer: Device?) {
        if (active?.peer === peer) return
        active?.close()
        active = null
        if (peer == null) return
        try {
            val board = requireNotNull(app.getSystemService(ClipboardManager::class.java))
            val session = Session(peer, board)
            active = session
            session.start()
        } catch (_: Exception) {
            bind(null)
            failed()
        }
    }

    fun shutdown() {
        bind(null)
        network.shutdown()
    }

    private inner class Session(val peer: Device, private val board: ClipboardManager) :
        ClipboardManager.OnPrimaryClipChangedListener {
        private val window = ClipWindow(System.currentTimeMillis(), stamp())
        private val decoder = Executors.newSingleThreadExecutor()
        private var cancellation: CancellationSignal? = null
        private var polling: Future<*>? = null
        private var conversion: Future<*>? = null

        private fun description() = clipboardItem { board.primaryClipDescription }
        private fun stamp() = description()?.timestamp ?: 0L
        private fun ClipDescription.ours() = extras?.getString(MARKER) == marker

        fun start() {
            network.execute {
                if (window.active) {
                    try { peer.setRelay(true) } catch (_: Exception) { pause() }
                }
            }
            board.addPrimaryClipChangedListener(this)
            polling = network.scheduleWithFixedDelay({
                try { take(window.revision) } catch (_: Exception) { pause() }
            }, 100, 150, TimeUnit.MILLISECONDS)
        }

        private fun pause() {
            main.post {
                if (active === this) {
                    bind(null)
                    failed()
                }
            }
        }

        private fun cancelConversion() {
            val signal = cancellation
            if (conversion?.cancel(true) == true && signal != null) {
                Thread({ runCatching { signal.cancel() } }, "KiteHop-image-cancel").start()
            }
            cancellation = null
            conversion = null
        }

        fun close() {
            window.close()
            runCatching { board.removePrimaryClipChangedListener(this) }
            polling?.cancel(false)
            cancelConversion()
            decoder.shutdownNow()
            network.execute { runCatching { peer.setRelay(false) } }
        }

        override fun onPrimaryClipChanged() {
            if (active !== this) return
            try {
                val description = description()
                val timestamp = description?.timestamp ?: 0L
                val ticket = window.changed(timestamp, description?.ours() == true) ?: return
                cancelConversion()
                val clip = if (timestamp == 0L) null else clipboardItem { board.primaryClip }
                val item = clip?.takeIf {
                    it.itemCount > 0 && it.description.timestamp == timestamp && !it.description.ours()
                }?.getItemAt(0)
                val localImage = RelayImageProvider.manualContent(item?.uri, description)
                val text = item?.text?.toString()?.let(::relayText)
                val uri = item?.uri?.takeIf { it.scheme == "content" && it.authority != app.packageName + ".relay" &&
                    description?.hasMimeType("image/*") == true }
                network.execute {
                    if (!window.current(ticket)) return@execute
                    // Even an unsupported format supersedes an older offer.
                    try {
                        when {
                            text != null -> peer.copyNow("text", text)
                            localImage != null -> peer.copyNow("png", localImage)
                            else -> peer.copyNow("", ByteArray(0))
                        }
                        window.sent(ticket)
                    } catch (_: Exception) { pause() }
                }
                if (text != null || uri == null) return
                val signal = CancellationSignal()
                cancellation = signal
                conversion = decoder.submit {
                    val png = runCatching { app.png(uri, signal) }.getOrNull() ?: return@submit
                    main.post {
                        if (active !== this || !window.unchanged(ticket, runCatching { stamp() }.getOrNull() ?: return@post))
                            return@post
                        network.execute {
                            try {
                                if (window.current(ticket) && !take(ticket) && window.current(ticket))
                                    peer.copyNow("png", png)
                            } catch (_: Exception) { pause() }
                        }
                    }
                }
            } catch (_: Exception) { pause() }
        }

        private fun take(ticket: Long): Boolean {
            if (!window.canTake(ticket)) return false
            val payload = peer.takeCopy() ?: return false
            if (!validCopy(payload)) return false
            val incoming = window.incoming(ticket) ?: return false
            val text = if (payload[0].toInt() == 1) receivedText(payload) ?: return true else null
            main.post {
                if (active !== this) return@post
                try {
                    if (!window.unchanged(incoming, stamp())) return@post
                    val extras = PersistableBundle().apply {
                        putString(MARKER, marker)
                        putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true)
                    }
                    if (text != null) {
                        val clip = ClipData.newPlainText("KiteHop", text)
                        clip.description.extras = extras
                        if (clipboardItem { board.setPrimaryClip(clip) } == null) return@post
                        RelayImageProvider.clear(app)
                    } else if (clipboardItem {
                        RelayImageProvider.publish(app, board, payload.copyOfRange(1, payload.size), extras)
                    } == null) return@post
                    description()?.takeIf { it.ours() }?.let { window.written(it.timestamp) }
                } catch (_: Exception) {
                    pause()
                }
            }
            return true
        }
    }
}

// Bound both the provider stream and the decoded pixels. No intermediate
// bitmap, input stream or compressed output is written to a file.
private class LimitedBytes : OutputStream() {
    private val buffer = ByteArrayOutputStream()
    override fun write(value: Int) {
        require(buffer.size() < MAX_PNG)
        buffer.write(value)
    }
    override fun write(bytes: ByteArray, offset: Int, length: Int) {
        require(length <= MAX_PNG - buffer.size() && !Thread.currentThread().isInterrupted)
        buffer.write(bytes, offset, length)
    }
    fun bytes() = buffer.toByteArray()
}

// Once the provider returns a pipe, cancellation has to close the local
// read end as well. A thread interrupt alone may leave the decoder blocked.
internal fun InputStream.readClipboardImage(signal: CancellationSignal): ByteArray {
    val source = LimitedBytes()
    signal.setOnCancelListener { runCatching { close() } }
    try {
        signal.throwIfCanceled()
        copyTo(source)
        signal.throwIfCanceled()
        return source.bytes()
    } finally {
        signal.setOnCancelListener(null)
    }
}

private fun Context.png(uri: Uri, signal: CancellationSignal): ByteArray? {
    val bytes = contentResolver.openAssetFileDescriptor(uri, "r", signal)?.use { fd ->
        fd.createInputStream().use { it.readClipboardImage(signal) }
    } ?: return null
    return clipboardPng(bytes)
}

internal fun clipboardPng(bytes: ByteArray): ByteArray? {
    require(bytes.size in 1..MAX_PNG)
    val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)
    val w = options.outWidth
    val h = options.outHeight
    if (w !in 1..8192 || h !in 1..8192 || w * h > (16 shl 20)) return null
    if (options.outMimeType == "image/png") return bytes
    val image = BitmapFactory.decodeByteArray(bytes, 0, bytes.size) ?: return null
    return try {
        val output = LimitedBytes()
        if (image.compress(Bitmap.CompressFormat.PNG, 100, output)) output.bytes() else null
    } finally {
        image.recycle()
    }
}
