package app.kitehop.sample

import android.app.Activity
import android.app.Instrumentation
import android.content.pm.ApplicationInfo
import android.os.Bundle
import android.os.SystemClock
import core.Core
import core.Device
import java.io.File
import java.net.InetSocketAddress
import java.net.Socket
import java.security.KeyStore
import java.util.UUID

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
            SampleStateTest.runAll()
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
