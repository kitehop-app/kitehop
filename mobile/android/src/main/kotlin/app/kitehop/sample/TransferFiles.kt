package app.kitehop.sample

import java.io.File
import java.io.InputStream
import java.io.InterruptedIOException
import java.io.OutputStream
import java.util.UUID
import java.util.concurrent.Executors

// A new lifetime owns new executors on every foreground open. A provider
// that ignores interruption can never occupy the next session's queue.
internal class TransferFiles(private val cache: File) : AutoCloseable {
    val uploads = Executors.newSingleThreadExecutor()
    val previews = Executors.newFixedThreadPool(2)
    @Volatile private var closed = false

    fun checkActive() {
        if (closed || Thread.currentThread().isInterrupted) throw InterruptedIOException()
    }

    fun copy(input: InputStream, output: OutputStream, limit: Long = Long.MAX_VALUE) {
        val buffer = ByteArray(65536)
        var remaining = limit
        while (true) {
            checkActive()
            val count = input.read(buffer)
            checkActive()
            if (count < 0) break
            require(count > 0 && count <= remaining)
            output.write(buffer, 0, count)
            remaining -= count
        }
        checkActive()
    }

    fun <T> staged(block: (File) -> T): T {
        val file = File(cache, "kh-transfer-" + UUID.randomUUID())
        synchronized(owners) {
            checkActive()
            owners[file] = this
        }
        return try {
            block(file)
        } finally {
            file.delete()
            synchronized(owners) { owners.remove(file) }
        }
    }

    override fun close() {
        closed = true
        uploads.shutdownNow()
        previews.shutdownNow()
    }

    companion object {
        private val owners = mutableMapOf<File, TransferFiles>()
        private val temporary = Regex("kh-transfer-[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}")

        // A process kill skips finally. Remove only our UUID-named temporary
        // files and never touch a concurrent foreground session's work.
        fun clean(cache: File) {
            for (file in cache.listFiles().orEmpty()) {
                if (!temporary.matches(file.name) || !file.isFile) continue
                val abandoned = synchronized(owners) { owners[file]?.closed != false }
                if (abandoned) file.delete()
            }
        }
    }
}
