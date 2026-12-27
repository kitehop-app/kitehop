package app.kitehop.sample

import android.app.Activity
import android.app.Instrumentation
import android.os.Bundle
import core.Core
import java.io.File
import java.security.KeyStore
import java.util.UUID

class NativeStorageTest : Instrumentation() {
    override fun onCreate(arguments: Bundle?) {
        super.onCreate(arguments)
        start()
    }

    override fun onStart() {
        val results = Bundle()
        try {
            SampleStateTest.runAll()
            sqliteAndNativeCredentialsSurviveReopening()
        } catch (failure: Throwable) {
            // Do not expose credentials, paths or database contents.
            results.putString(REPORT_KEY_STREAMRESULT, "Device checks failed (${failure.javaClass.simpleName}).\n")
            finish(Activity.RESULT_CANCELED, results)
            return
        }
        results.putString(REPORT_KEY_STREAMRESULT, "Message, pairing, Keystore and SQLite checks passed.\n")
        finish(Activity.RESULT_OK, results)
    }

    private fun sqliteAndNativeCredentialsSurviveReopening() {
        val app = targetContext.applicationContext
        go.Seq.setContext(app)
        val alias = "app.kitehop.sample.instrumentation." + UUID.randomUUID()
        val sandbox = File(app.noBackupFilesDir, alias)
        val credentials = File(sandbox, "credentials")
        val directory = File(sandbox, "device").absolutePath
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        try {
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

            fun reopen(): Snapshot {
                val device = Core.open(directory, AndroidVault(credentials, alias))
                return try {
                    Snapshot.parse(device.snapshot())
                } finally {
                    device.close()
                }
            }
            val before = reopen()
            check(File(directory, "local/store.db").isFile)
            check(store.containsAlias(alias))
            check(checkNotNull(credentials.listFiles()).size >= 2)
            check(before.id == reopen().id)
        } finally {
            store.deleteEntry(alias)
            sandbox.deleteRecursively()
        }
    }
}
