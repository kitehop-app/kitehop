package app.kitehop.sample

import android.app.Application
import android.net.ConnectivityManager
import android.net.nsd.NsdManager
import android.os.Handler
import android.os.Looper
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.lifecycle.AndroidViewModel
import core.Core
import core.Device
import java.io.File
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.ScheduledThreadPoolExecutor
import java.util.concurrent.TimeUnit

internal data class Screen(
    val snapshot: Snapshot? = null,
    val addresses: List<String> = emptyList(),
    val discoveryFailed: Boolean = false,
    val connected: Boolean = false,
    val incoming: Message? = null,
    val checked: Message? = null,
    val sent: Message? = null,
    val error: Int? = null,
    val busy: Boolean = false,
)

internal class SampleModel(private val app: Application) : AndroidViewModel(app) {
    var screen by mutableStateOf(Screen())
        private set

    private val main = Handler(Looper.getMainLooper())
    private val worker = ScheduledThreadPoolExecutor(1)
    private val directory = File(app.noBackupFilesDir, "device").absolutePath
    private val keys = AndroidVault(File(app.noBackupFilesDir, "credentials"))
    private var active = false
    private var acting = false
    private var generation = 0L

    // Everything below runs on a single worker. The Go core may call the
    // independently synchronized credential provider from additional threads.
    private var session = 0L
    private var device: Device? = null
    private var nearby: NearbyDevices? = null
    private var manual = ""
    private var baseline = emptySet<String>()
    private var current = Screen()

    private var pollTask: ScheduledFuture<*>? = null

    fun start() {
        if (active) return
        active = true
        val next = ++generation
        worker.execute {
            session = next
            open()
        }
    }

    fun stop() {
        if (!active) return
        active = false
        acting = false
        generation++
        screen = Screen()
        worker.execute {
            runCatching { closeDevice() }
            current = Screen()
            baseline = emptySet()
            manual = ""
        }
    }

    override fun onCleared() {
        stop()
        worker.shutdown()
    }

    private fun publish(next: Screen) {
        current = next
        val expected = session
        main.post {
            if (active && generation == expected) screen = next.copy(busy = acting)
        }
    }

    private fun closeDevice() {
        pollTask?.cancel(false)
        pollTask = null
        nearby?.close()
        nearby = null
        val previous = device
        device = null
        previous?.close()
    }

    private fun failClosed() {
        runCatching { closeDevice() }
        publish(Screen(error = R.string.error_storage))
    }

    private fun open(target: Message? = null) {
        try {
            val previous = current.snapshot
            closeDevice()
            if (previous == null) {
                go.Seq.setContext(app)
                device = Core.open(directory, keys)
            }
            val before = previous ?: Snapshot.parse(requireNotNull(device).snapshot())
            if (previous == null) {
                baseline = before.messages.map { it.id }.toSet()
                closeDevice()
            }
            val next = Core.open(directory, keys)
            device = next
            val restored = Snapshot.parse(next.snapshot())
            check(restored.id == before.id)
            val checked = target?.takeIf { before.matchesAfterReopen(restored, it) }
            val failure = if (target != null && checked == null) R.string.error_verify else null
            publish(
                current.copy(
                    snapshot = restored, addresses = emptyList(), discoveryFailed = false,
                    checked = checked, error = failure, busy = false,
                )
            )
            val nsd = app.getSystemService(NsdManager::class.java)
            val network = app.getSystemService(ConnectivityManager::class.java)
            if (nsd != null && network != null) {
                nearby = NearbyDevices(nsd, network, worker, ::discovered).also { it.start(restored.port) }
            } else {
                publish(current.copy(discoveryFailed = true))
            }
            refreshPeers()
            poll()
            pollTask = worker.scheduleWithFixedDelay({
                try {
                    poll()
                } catch (_: Exception) {
                    failClosed()
                }
            }, 500, 500, TimeUnit.MILLISECONDS)
        } catch (_: Exception) {
            failClosed()
        } catch (_: LinkageError) {
            runCatching { closeDevice() }
            publish(Screen(error = R.string.error_binding))
        }
    }

    private fun discovered(addresses: List<String>, failed: Boolean) {
        publish(current.copy(addresses = addresses, discoveryFailed = failed))
        refreshPeers()
    }

    private fun refreshPeers() {
        try {
            updatePeers(manual)
        } catch (_: Exception) {
            publish(current.copy(discoveryFailed = true))
        }
    }

    private fun updatePeers(address: String) {
        val peer = requireNotNull(device)
        val complete = setTargets(current.addresses, address, peer::setPeers)
        manual = address
        if (!complete) publish(current.copy(discoveryFailed = true))
    }

    private fun poll() {
        val now = Snapshot.parse(requireNotNull(device).snapshot())
        val authenticated = current.connected || now.online > 0
        val paired = now.grouped && current.snapshot?.grouped != true
        // A short authenticated session can end between two snapshots.
        val incoming = now.receivedSince(baseline)
        val next = current.copy(
            snapshot = now, connected = authenticated, incoming = incoming,
            checked = current.checked?.takeIf { it == incoming }, busy = false,
        )
        if (next != current) publish(next)
        if (paired) refreshPeers()
    }

    private fun perform(block: () -> Unit) {
        if (!active || acting) return
        acting = true
        screen = screen.copy(busy = true)
        val expected = generation
        worker.execute {
            try {
                block()
            } finally {
                main.post {
                    if (active && generation == expected) {
                        acting = false
                        screen = screen.copy(busy = false)
                    }
                }
            }
        }
    }

    private fun action(block: (Device, Snapshot) -> Unit) = perform {
        val peer = device ?: return@perform
        try {
            publish(current.copy(error = null))
            block(peer, Snapshot.parse(peer.snapshot()))
            poll()
        } catch (_: Exception) {
            publish(current.copy(error = R.string.error_action))
        }
    }

    fun retry() = perform { open() }

    fun join(address: String) = action { peer, snapshot ->
        val target = snapshot.joinTarget(address)
        require(snapshot.pending || validAddress(target))
        peer.join(target, "KiteHop Android")
        if (target.isNotEmpty()) manual = target
    }

    fun answer(token: String, accept: Boolean) = action { peer, snapshot ->
        check(snapshot.step == "confirm" && snapshot.token == token && token.isNotEmpty())
        peer.confirm(token, accept)
    }

    fun cancel() = action { peer, snapshot ->
        if (snapshot.pairing) peer.cancel()
    }

    fun connect(address: String) = action { _, snapshot ->
        check(snapshot.grouped)
        val target = address.trim()
        require(validAddress(target))
        updatePeers(target)
    }

    fun send(text: String) = action { peer, snapshot ->
        check(snapshot.grouped && snapshot.online > 0)
        require(text.isNotBlank() && text.toByteArray().size <= 1024)
        val id = peer.send(text)
        publish(current.copy(sent = Message(id, snapshot.id, text)))
    }

    fun verify(target: Message) {
        if (screen.incoming == target) perform { open(target) }
    }

    private fun validAddress(address: String): Boolean =
        address.isNotBlank() && address.toByteArray().size <= 512 &&
            address.none { it.isWhitespace() || it.isISOControl() }
}
