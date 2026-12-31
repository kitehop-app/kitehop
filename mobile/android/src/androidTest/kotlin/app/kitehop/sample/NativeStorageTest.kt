package app.kitehop.sample

import android.app.Activity
import android.app.Instrumentation
import android.content.pm.ApplicationInfo
import android.os.Bundle
import android.os.CancellationSignal
import android.os.SystemClock
import core.Core
import core.Device
import java.io.ByteArrayInputStream
import java.io.File
import java.io.InputStream
import java.net.InetSocketAddress
import java.net.Socket
import java.nio.channels.Channels
import java.nio.channels.Pipe
import java.security.KeyStore
import java.util.UUID
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import org.json.JSONObject

class NativeStorageTest : Instrumentation() {
    private var desktopPort: Int? = null
    private var stopPort = 0
    private var stage = "configuration"
        set(value) {
            field = value
            if (desktopPort != null) sendStatus(0, Bundle().apply { putString("khStage", value) })
        }

    override fun onCreate(arguments: Bundle?) {
        super.onCreate(arguments)
        if (arguments?.containsKey("khDesktopPort") == true) {
            stopPort = arguments.getString("khStopPort")?.toIntOrNull() ?: 0
            desktopPort = arguments.getString("khDesktopPort")
                ?.takeIf { it.matches(Regex("[0-9]{1,5}")) }?.toIntOrNull() ?: 0
        }
        start()
    }

    override fun onStart() {
        val results = Bundle()
        try {
            val port = desktopPort
            if (port != null) {
                stage = "configuration"
                require(port in 1..65535 && stopPort in 1..65535 && port != stopPort)
                check(targetContext.applicationInfo.flags and ApplicationInfo.FLAG_DEBUGGABLE != 0)
            }
            stage = "sample state"
            SampleStateTest.runAll(targetContext.cacheDir)
            stage = "theme"
            ThemeTest.verify(targetContext)
            stage = "message rendering"
            messageRendering()
            clipboardPipeCancellation()
            stage = "native storage"
            go.Seq.setContext(targetContext.applicationContext)
            sqliteAndNativeCredentialsSurviveReopening()
            if (port != null) {
                isolated { fixture, _ -> exchangeWithDesktop(fixture, port) }
                sendStatus(3, Bundle().apply { putString("khOffline", "verified") })
            }
        } catch (failure: Throwable) {
            // Never include exception messages, identifiers, prompts or payloads.
            val site = failure.stackTrace.firstOrNull {
                it.fileName == "NativeStorageTest.kt" || it.fileName == "SampleStateTest.kt"
            }
            if (site != null && site.lineNumber > 0) {
                sendStatus(0, Bundle().apply { putInt("khFailureLine", site.lineNumber) })
            }
            results.putString(REPORT_KEY_STREAMRESULT, "Device checks failed at $stage (${failure.javaClass.simpleName}).\n")
            finish(Activity.RESULT_CANCELED, results)
            return
        }
        results.putString(REPORT_KEY_STREAMRESULT, "Message, pairing, Keystore and SQLite checks passed.\n")
        finish(Activity.RESULT_OK, results)
    }

    // Exercise native metrics and rendering without reading or changing
    // the system clipboard or opening a network resource.
    private fun messageRendering() {
        val message = formatMessage("**Area**: \\(\\frac{a}{b}\\)")
        val raw = message.styled(400, 32f, -1, 0) as android.text.Spanned
        var touches: Result<Unit>? = null
        runOnMainSync {
            touches = runCatching {
                val bubble = SelectableMessage(targetContext, selectable = false).apply { text = raw }
                val detail = SelectableMessage(targetContext, selectable = true).apply { text = raw }
                check(!bubble.isTextSelectable && detail.isTextSelectable)
                val down = android.view.MotionEvent.obtain(0, 0, android.view.MotionEvent.ACTION_DOWN, 1f, 1f, 0)
                try {
                    check(!bubble.dispatchTouchEvent(down)) { "Bubble text consumed the gesture" }
                } finally {
                    down.recycle()
                }
                val displayed = detail.text as android.text.Spannable
                android.text.Selection.setSelection(displayed, 1, 3)
                check(selectedText(displayed, detail.selectionStart, detail.selectionEnd) == "re")
            }
        }
        checkNotNull(touches).getOrThrow()
        val spans = raw.getSpans(0, raw.length, android.text.style.ReplacementSpan::class.java)
        val formula = spans.single()
        val paint = android.graphics.Paint().apply { color = -1; textSize = 32f }
        val metrics = android.graphics.Paint.FontMetricsInt()
        val start = raw.getSpanStart(formula)
        val end = raw.getSpanEnd(formula)
        val width = formula.getSize(paint, raw, start, end, metrics)
        val height = metrics.descent - metrics.ascent
        check(width in 1..400 && height > 32 && selectedText(raw, 0, 4) == "Area")
        val bitmap = android.graphics.Bitmap.createBitmap(width, height, android.graphics.Bitmap.Config.ARGB_8888)
        try {
            formula.draw(android.graphics.Canvas(bitmap), raw, start, end, 0f, 0, -metrics.ascent, height, paint)
            val pixels = IntArray(width * height)
            bitmap.getPixels(pixels, 0, width, 0, 0, width, height)
            check(pixels.any { it != 0 })
            val result = java.io.ByteArrayOutputStream()
            check(bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, result))
            val png = result.toByteArray()
            check(clipboardPng(png).contentEquals(png))
        } finally {
            bitmap.recycle()
        }
    }

    private class Fixture(sandbox: File, val alias: String) {
        val credentials = File(sandbox, "credentials")
        val directory = File(sandbox, "device").absolutePath

        fun <T> withDevice(block: (Device) -> T): T {
            val device = Core.open(directory, AndroidVault(credentials, alias))
            return try {
                block(device)
            } finally {
                device.close()
            }
        }
    }

    private fun isolated(test: (Fixture, KeyStore) -> Unit) {
        val alias = "app.kitehop.sample.instrumentation." + UUID.randomUUID()
        val sandbox = File(targetContext.applicationContext.noBackupFilesDir, alias)
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        check(!store.containsAlias(alias) && sandbox.mkdir())
        try {
            test(Fixture(sandbox, alias), store)
        } finally {
            try {
                store.deleteEntry(alias)
            } finally {
                check(sandbox.deleteRecursively())
            }
        }
    }

    private fun sqliteAndNativeCredentialsSurviveReopening() = isolated { fixture, store ->
        val alias = fixture.alias
        val credentials = fixture.credentials
        val vault = AndroidVault(credentials, alias)
        val opaque = "v1:opaque-local-test-value"
        check(vault.read("test") == "missing")
        check(vault.write("test", opaque))
        check(store.getKey(alias, null).encoded == null)
        check(AndroidVault(credentials, alias).read("test") == opaque)
        val entry = checkNotNull(credentials.listFiles()).single()
        check(!entry.readText().contains(opaque))
        check(vault.write("second", "v1:another-test-value"))
        val second = checkNotNull(credentials.listFiles()).single { it != entry }
        entry.writeBytes(second.readBytes())
        check(vault.read("test").isEmpty())
        check(vault.read("second") == "v1:another-test-value")
        entry.writeBytes(byteArrayOf(1, 2))
        check(vault.read("test").isEmpty())
        check(vault.remove("test") == 1L)
        check(vault.remove("test") == 0L)
        store.deleteEntry(alias)
        check(vault.read("second").isEmpty())
        check(!vault.write("third", opaque))
        check(!store.containsAlias(alias))
        check(vault.remove("second") == 1L)
        check(checkNotNull(credentials.listFiles()).isEmpty())

        stage = "native reopen"
        fun reopen() = fixture.withDevice { Snapshot.parse(it.snapshot()) }
        val before = reopen()
        check(File(fixture.directory, "local/store.db").isFile)
        check(store.containsAlias(alias))
        check(checkNotNull(credentials.listFiles()).size >= 2)
        check(before.id == reopen().id)
        chatStorage(fixture)
    }

    private fun chatStorage(fixture: Fixture) {
        fun Device.get(path: String) = JSONObject(request("GET", path, ""))
        val (chat, data) = fixture.withDevice { peer ->
            val main = peer.get("/chats").rooms().single()
            // Use an isolated offline peer. Never read or write the system clipboard.
            check(clipboardItem<Unit> { throw android.os.TransactionTooLargeException() } == null)
            check(clipboardItem<Unit> { throw RuntimeException(android.os.TransactionTooLargeException()) } == null)
            check(clipboardItem { "next" } == "next")
            check(runCatching { clipboardItem<Unit> { throw SecurityException() } }.isFailure)
            check(!validCopy(peer.takeCopy()))
            peer.setRelay(true)
            peer.copyNow("text", "local".toByteArray())
            peer.copyNow("", ByteArray(0))
            check(!validCopy(peer.takeCopy()))
            peer.setRelay(false)
            check(runCatching { peer.copyNow("text", "off".toByteArray()) }.isFailure)
            peer.request("POST", main.path + "/preferences", """{"preview":"private"}""")
            val alias = JSONObject().put("device", main.device).put("name", "Phone")
            peer.request("POST", main.path + "/alias", alias.toString())
            val group = JSONObject(peer.request("POST", "/chats",
                """{"name":"Project","icon":"star","devices":[]}""")).room()
            check(!group.primary && group.grouped && group.device != main.device)
            val input = File(fixture.directory, "input.txt").apply { writeText("hello 文件") }
            val id = peer.sendFile(group.id, input.path, input.name, "")
            check(runCatching { peer.exportFile(main.id, id, File(fixture.directory, "invalid").path) }.isFailure)
            group to id
        }
        fixture.withDevice { peer ->
            val rooms = peer.get("/chats").rooms()
            val library = Library.read(rooms, peer.get(rooms.first().path + "/status"))
            check(library.self.name == "Phone" && library.main.primary && library.preview == Preview.Hidden)
            check(library.main.latest == null && library.room(chat.id)?.latest?.id == data)
            val query = Query(chat.id, "input", Category.File)
            val batch = readBatch(chat, query, null) { peer.get(it) }
            val file = batch.records.single()
            check(file.id == data && file.file == "input.txt" && batch.files[data]?.ready == true)
            val output = File(fixture.directory, "output.txt")
            peer.exportFile(chat.id, file.id, output.path)
            check(output.readText() == "hello 文件")
            check(runCatching { peer.exportFile(chat.id, file.id, output.path) }.isFailure)
            check(output.readText() == "hello 文件")
            val owner = requireNotNull(library.room(chat.id))
            check(owner.allows(ChatAction.Dissolve))
            owner.end(ChatAction.Dissolve) { path, body -> JSONObject(peer.request("POST", path, body.toString())) }
        }
        fixture.withDevice { peer ->
            val local = peer.get("/chats").rooms().single { it.id == chat.id }
            check(local.dissolved && !local.writable && !local.canInvite(local.device))
            val batch = readBatch(local, Query(chat.id, "input", Category.File), null) { peer.get(it) }
            check(batch.records.single().id == data && batch.files[data]?.ready == true)
            val output = File(fixture.directory, "retained.txt")
            peer.exportFile(chat.id, data, output.path)
            check(output.readText() == "hello 文件")
            check(runCatching { peer.request("POST", local.path + "/messages", """{"text":"later"}""") }.isFailure)
            local.end(ChatAction.Leave) { path, body -> JSONObject(peer.request("POST", path, body.toString())) }
            check(peer.get("/chats").rooms().single().primary && output.readText() == "hello 文件")
        }
    }

    // Only the optional emulator test communicates with a controller. It
    // owns a separate identity and never uses the interactive sample's keys.
    private fun exchangeWithDesktop(fixture: Fixture, port: Int) {
        val deadline = SystemClock.elapsedRealtime() + 90_000L
        stage = "opening test device"
        val offline = fixture.withDevice { device ->
            val initial = Snapshot.parse(device.snapshot())
            check(!initial.grouped && !initial.pending && initial.messages.isEmpty())
            val phone = initial.id
            fun await(phase: String, ready: (Snapshot) -> Boolean): Snapshot {
                stage = phase
                val end = minOf(deadline, SystemClock.elapsedRealtime() + 30_000L)
                while (SystemClock.elapsedRealtime() < end) {
                    val state = Snapshot.parse(device.snapshot())
                    check(state.id == phone && state.online in 0..1)
                    check(!state.pending && state.step != "failed" && state.error.isEmpty())
                    if (ready(state)) return state
                    Thread.sleep(100)
                }
                error("Test phase timed out")
            }

            stage = "starting pairing"
            device.join("10.0.2.2:$port", "Android test")
            val digits = await("pairing code") {
                check(it.step == "connecting" || it.step == "code")
                it.step == "code"
            }.code
            sendStatus(1, Bundle().apply { putString("khCode", digits) })
            val confirmation = await("desktop confirmation") {
                check(it.code == digits && (it.step == "code" || it.step == "confirm"))
                it.step == "confirm"
            }
            device.confirm(confirmation.token, true)

            val received = await("authenticated desktop message") {
                check(it.step == "connecting" || it.step == "joined")
                check(it.messages.size <= 1)
                it.messages.singleOrNull()?.let { message ->
                    check(message.author != phone && message.text == "Desktop to Android · 桌面")
                }
                it.grouped && it.online == 1 && it.messages.size == 1
            }.messages.single()
            stage = "sending reply"
            val text = "Android to desktop · 手机"
            val sent = Message(device.send(text), phone, text)
            check(sent.id.matches(Regex("[a-f0-9]{64}")) && sent.id != received.id)
            val ids = listOf(phone, received.author, received.id, sent.id).joinToString(":")
            // A momentary loss of connectivity must not trigger a reopen
            // before the desktop verifies our reply and completes shutdown.
            stage = "desktop shutdown"
            Socket().use { signal ->
                signal.connect(InetSocketAddress("10.0.2.2", stopPort), 5_000)
                signal.soTimeout = 25_000
                sendStatus(2, Bundle().apply { putString("khExchange", ids) })
                check(signal.getInputStream().read() == 1)
            }

            await("desktop shutdown") {
                check(it.grouped && it.step == "joined")
                check(it.messages.size == 2 && received in it.messages && sent in it.messages)
                it.online == 0
            }
        }

        stage = "offline reopen"
        fixture.withDevice { device ->
            val restored = Snapshot.parse(device.snapshot())
            check(restored.id == offline.id && restored.grouped && !restored.pending)
            check(restored.step == "joined" && restored.online == 0)
            check(restored.messages.size == 2 && restored.messages.containsAll(offline.messages))
        }
    }
}

// Keep the writer open and silent. Only the local cancellation listener can
// release this read and allow the next image to run on the same executor.
internal fun clipboardPipeCancellation() {
    val decoder = Executors.newSingleThreadExecutor()
    val pipe = Pipe.open()
    val reading = CountDownLatch(1)
    val signal = CancellationSignal()
    val stream = object : InputStream() {
        private val input = Channels.newInputStream(pipe.source())
        override fun read(): Int {
            reading.countDown()
            return input.read()
        }
        override fun close() = input.close()
    }
    try {
        val first = decoder.submit<Boolean> { runCatching { stream.readClipboardImage(signal) }.isFailure }
        check(reading.await(5, TimeUnit.SECONDS))
        signal.cancel()
        check(first.get(5, TimeUnit.SECONDS) && !pipe.source().isOpen)
        val next = decoder.submit<Boolean> {
            val done = CancellationSignal()
            val input = object : ByteArrayInputStream(byteArrayOf(42)) {
                var closed = false
                override fun close() { closed = true }
            }
            check(input.readClipboardImage(done).contentEquals(byteArrayOf(42)))
            done.cancel()
            check(!input.closed)
            runCatching { input.readClipboardImage(done) }.isFailure && input.closed
        }
        check(next.get(5, TimeUnit.SECONDS))
    } finally {
        pipe.sink().close()
        stream.close()
        decoder.shutdownNow()
    }
}
