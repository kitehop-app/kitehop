package app.kitehop.sample

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.AtomicFile
import core.KeyStore
import java.io.File
import java.security.MessageDigest
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

// Go owns the credential format. Android keeps the wrapping key non-exportable
// and binds each encrypted value to its logical name.
internal class AndroidVault(
    private val directory: File,
    private val alias: String = "app.kitehop.sample.wrap.v1",
) : KeyStore {
    private val store by lazy {
        java.security.KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
    }

    private fun wrappingKey(create: Boolean): SecretKey {
        if (store.containsAlias(alias)) return store.getKey(alias, null) as SecretKey
        // A missing key must never cause silent replacement of existing data.
        check(create && directory.list()?.isEmpty() == true)
        val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        generator.init(
            KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .build()
        )
        return generator.generateKey()
    }

    private fun entry(name: String): AtomicFile {
        check(directory.isDirectory || directory.mkdirs())
        val digest = MessageDigest.getInstance("SHA-256").digest(name.toByteArray())
        val file = File(directory, Base64.getUrlEncoder().withoutPadding().encodeToString(digest))
        return AtomicFile(file)
    }

    private fun exists(file: AtomicFile): Boolean {
        val entries = checkNotNull(directory.list())
        val name = file.baseFile.name
        return name in entries || name + ".bak" in entries
    }

    @Synchronized
    override fun read(name: String): String {
        return try {
            val file = entry(name)
            if (!exists(file)) return "missing"
            val encrypted = file.readFully()
            check(encrypted.size >= IV_SIZE + 16)
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, wrappingKey(false), GCMParameterSpec(128, encrypted, 0, IV_SIZE))
            cipher.updateAAD(name.toByteArray())
            String(cipher.doFinal(encrypted, IV_SIZE, encrypted.size - IV_SIZE), Charsets.UTF_8)
        } catch (_: Exception) {
            ""
        }
    }

    @Synchronized
    override fun write(name: String, value: String): Boolean {
        return try {
            val file = entry(name)
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.ENCRYPT_MODE, wrappingKey(true))
            cipher.updateAAD(name.toByteArray())
            check(cipher.iv.size == IV_SIZE)
            val encrypted = cipher.iv + cipher.doFinal(value.toByteArray())
            val output = file.startWrite()
            try {
                output.write(encrypted)
                file.finishWrite(output)
            } catch (failure: Exception) {
                file.failWrite(output)
                throw failure
            }
            file.readFully().contentEquals(encrypted)
        } catch (_: Exception) {
            false
        }
    }

    @Synchronized
    override fun remove(name: String): Long {
        return try {
            val file = entry(name)
            if (!exists(file)) return 0L
            file.delete()
            if (exists(file)) -1L else 1L
        } catch (_: Exception) {
            -1L
        }
    }

    private companion object {
        const val IV_SIZE = 12
    }
}
