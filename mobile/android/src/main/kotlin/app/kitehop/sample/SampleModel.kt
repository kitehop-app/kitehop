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
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.launch
import core.Core
import core.Device
import java.io.File
import java.util.concurrent.Callable
import java.util.concurrent.Executors
import org.json.JSONArray
import org.json.JSONObject
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.ScheduledThreadPoolExecutor
import java.util.concurrent.TimeUnit

internal data class Screen(
    val snapshot: Snapshot? = null,
    val library: Library? = null,
    val results: Results? = null,
    val restores: List<RestorePlan> = emptyList(),
    val reading: Boolean = false,
    val readFailed: Boolean = false,
    val addresses: List<String> = emptyList(),
    val localAddresses: List<String> = emptyList(),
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

    val nav = Navigation()
    private val prefs = app.getSharedPreferences("appearance", Application.MODE_PRIVATE)
    var theme by mutableStateOf(prefs.getString("theme", "system").orEmpty())
        private set
    fun changeTheme(value: String) {
        prefs.edit().putString("theme", value).apply()
        theme = value
    }
    private val notices = Notices()
    var notice by mutableStateOf<Notice?>(null)
        private set
    var focused by mutableStateOf(false)
        private set
    private var pendingCopy by mutableStateOf<Document?>(null)
    val copying get() = pendingCopy?.record?.key
    private var documents: Documents? = null
    var transferring by mutableStateOf(false)
        private set

    private fun attach(peer: Device?) {
        pendingCopy = null
        // Stop also detaches when switching apps to paste. Only an actual
        // foreground session replacement should invalidate that clipboard URI.
        if (active && documents != null && documents?.peer !== peer) RelayImageProvider.clear(app)
        documents?.close()
        transferring = false
        documents = peer?.let { Documents(app, it) }
        screen.library?.let { documents?.retain(it) }
        refreshRelay()
    }
    var sharing by mutableStateOf(prefs.getBoolean("relay", false))
        private set
    var relayPaused by mutableStateOf(false)
        private set
    private val relay = ClipboardRelay(app) { relayPaused = true }

    fun clipboard(enabled: Boolean) {
        sharing = enabled
        prefs.edit().putBoolean("relay", enabled).apply()
        if (!enabled) RelayImageProvider.clear(app)
        refreshRelay()
    }

    private fun refreshRelay() {
        relayPaused = false
        relay.bind(documents?.peer.takeIf { sharing && active && focused })
    }

    fun pause() {
        pendingCopy = null
        focusWindow(false)
    }

    fun focusWindow(hasFocus: Boolean) {
        if (focused == hasFocus) return
        focused = hasFocus
        if (focused) RelayImageProvider.reconcile(app, regainedFocus = true)
        notice = null
        notices.reset(System.currentTimeMillis())
        if (focused) screen.library?.let { notices.accept(it, null) }
        refreshRelay()
    }

    fun dismissNotice() { notice = null }

    fun selectPreview(level: Preview) = action { peer, _ ->
        val room = requireNotNull(current.library).main
        peer.post(room.path + "/preferences", JSONObject().put("preview", level.value))
    }

    private val readers = Executors.newFixedThreadPool(3)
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
    private var focus: Query? = null
    private var updateFilesAt = 0L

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
        focusWindow(false)
        attach(null)
        acting = false
        generation++
        screen = Screen()
        // A reopened, already grouped primary reports "joined" even when
        // a previous add attempt was canceled while leaving the app.
        (nav.page as? Page.Pair)?.started = false
        worker.execute {
            runCatching { closeDevice() }
            current = Screen()
            focus = null
            baseline = emptySet()
            manual = ""
        }
    }

    override fun onCleared() {
        stop()
        relay.shutdown()
        worker.execute { readers.shutdown() }
        worker.shutdown()
    }

    private fun publish(next: Screen) {
        current = next
        val expected = session
        main.post {
            if (active && generation == expected) {
                if (next.library != null && next.library !== screen.library) {
                    nav.reconcile(next.library)
                    documents?.retain(next.library)
                    if (notice?.let { next.library.room(it.room)?.writable != true } == true) notice = null
                    val room = (nav.page as? Page.Members)?.room
                    if (room != null && screen.library?.room(room)?.dissolved == false &&
                        next.library.room(room)?.dissolved == true) nav.back()
                }
                if (focused && next.library != null) {
                    val visible = when (val page = nav.page) {
                        is Page.Chat -> page.id
                        is Page.Members -> page.room
                        is Page.Search -> page.query.scope
                        else -> null
                    }
                    val update = notices.accept(next.library, visible)
                    if (update != null && nav.page !is Page.Pair) notice = update
                }
                if (next.library == null || next.library.preview != screen.library?.preview) notice = null
                screen = next.copy(busy = acting)
            }
        }
    }

    private fun closeDevice() {
        pollTask?.cancel(false)
        pollTask = null
        nearby?.close()
        nearby = null
        val previous = device
        device = null
        if (previous != null) main.post {
            if (documents?.peer === previous) attach(null)
        }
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
            TransferFiles.clean(app.cacheDir)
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
            onSuccess { attach(next) }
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

    private fun poll(force: Boolean = false) {
        val now = Snapshot.parse(requireNotNull(device).snapshot())
        val authenticated = current.connected || now.online > 0
        val paired = now.grouped && current.snapshot?.grouped != true
        // A short authenticated session can end between two snapshots.
        val incoming = now.receivedSince(baseline)
        val previous = current.library
        val next = current.copy(
            snapshot = now, connected = authenticated, incoming = incoming,
            localAddresses = if (now.step == "waiting_join") LocalSubnet.current().mapNotNull {
                val ip = it.host.hostAddress ?: return@mapNotNull null
                if (':' in ip) "[$ip]:${now.port}" else "$ip:${now.port}"
            }.distinct() else emptyList(),
            checked = current.checked?.takeIf { it == incoming }, busy = false,
        )
        if (next != current) publish(next)
        if (paired) refreshPeers()
        try {
            val peer = requireNotNull(device)
            val rooms = peer.get("/chats").rooms()
            val library = Library.read(rooms, peer.get(rooms.first().path + "/status"))
            val plans = if (now.grouped && !now.pairing && !library.removed) {
                // An unavailable decision must not take messages offline.
                try { peer.get(library.main.path + "/restore").restorePlans() }
                catch (_: Exception) { emptyList() }
            } else emptyList()
            if (previous != library || current.restores != plans)
                publish(current.copy(library = library, restores = plans, readFailed = false))
            val refreshFiles = current.results?.batches?.values?.any { batch ->
                batch.transferring
            } == true && android.os.SystemClock.elapsedRealtime() >= updateFilesAt
            if (force || previous != library) focus?.let { load(it) }
            else if (refreshFiles) focus?.let { load(it, filesOnly = true) }
        } catch (_: Exception) {
            // Pairing can temporarily make status unavailable. Never replace
            // the credential or discard a pending confirmation on a read error.
            if (current.library != null || !current.readFailed)
                publish(current.copy(library = null, results = null, readFailed = true))
        }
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
        } catch (_: Exception) {
            publish(current.copy(error = R.string.error_action))
        }
        // A rejected operation may have consumed a one-use prompt.
        refreshAfterAction()
    }

    private fun refreshAfterAction() {
        try {
            poll(force = true)
        } catch (_: Exception) {
            failClosed()
        }
    }

    fun retry() = perform { open() }

    private fun Device.get(path: String) = JSONObject(request("GET", path, ""))
    private fun Device.post(path: String, body: JSONObject) = JSONObject(request("POST", path, body.toString()))

    fun watch(query: Query?) {
        worker.execute {
            focus = query
            if (query != null) load(query)
            else publish(current.copy(results = null, readFailed = false))
        }
    }

    fun more(query: Query) {
        worker.execute {
            if (query == focus && current.results?.query == query) load(query, older = true)
        }
    }

    private fun load(query: Query, older: Boolean = false, filesOnly: Boolean = false) {
        val peer = device ?: return
        val library = current.library ?: return
        val previous = current.results?.takeIf { it.query == query }
        if (!filesOnly) publish(current.copy(results = previous, reading = true, readFailed = false))
        try {
            val rooms = library.rooms.filter { it.available && (query.scope == null || it.id == query.scope) }
            val requests = rooms.map { room ->
                Callable {
                    val old = previous?.batches?.get(room.id)
                    val batch = when {
                        filesOnly && old != null && !old.transferring -> old
                        filesOnly && old != null -> old.copy(files = readFiles(room, old.records) { peer.get(it) })
                        older -> readBatch(room, query, old) { peer.get(it) }
                        else -> readBatch(room, query, null, old?.pages ?: 1) { peer.get(it) }
                    }
                    room.id to batch
                }
            }
            val batches = readers.invokeAll(requests).associate { it.get() }
            updateFilesAt = android.os.SystemClock.elapsedRealtime() + 2500
            publish(current.copy(results = Results(query, batches), reading = false, readFailed = false))
        } catch (_: Exception) {
            updateFilesAt = android.os.SystemClock.elapsedRealtime() + 2500
            publish(current.copy(reading = false, readFailed = true))
        }
    }

    private fun onSuccess(done: () -> Unit) {
        val expected = session
        main.post { if (active && generation == expected) done() }
    }

    fun submit(room: Room?, name: String, icon: String, ids: Set<String>, done: (String) -> Unit) =
        action { peer, _ ->
            val body = JSONObject().put("devices", JSONArray(ids.toList()))
            val result = if (room == null)
                peer.post("/chats", body.put("name", name.trim()).put("icon", icon))
            else {
                check(!room.primary && writable(room))
                peer.post(room.path + "/invite", body)
            }
            val id = result.room().id
            onSuccess { done(id) }
        }

    fun rename(peerID: String, name: String, done: () -> Unit) = action { peer, _ ->
        val library = requireNotNull(current.library)
        require(name.isEmpty() || library.validAlias(peerID, name))
        peer.post(library.main.path + "/alias", JSONObject().put("device", peerID).put("name", name.trim()))
        onSuccess(done)
    }

    fun post(room: Room, text: String) = action { peer, _ ->
        require(writable(room) && text.isNotBlank() && text.toByteArray().size <= (1 shl 20))
        peer.post(room.path + "/messages", JSONObject().put("text", text))
        onSuccess { if (nav.drafts[room.draftKey] == text) nav.drafts.remove(room.draftKey) }
    }

    private fun writable(room: Room) = current.library?.room(room.id)?.let {
        it.device == room.device && it.writable
    } == true

    fun endChat(room: Room, choice: ChatAction) = action { peer, _ ->
        val latest = current.library?.room(room.id)
        if (latest == null || latest.device != room.device || latest.name != room.name || latest.dissolved != room.dissolved ||
            !latest.allows(choice)) {
            publish(current.copy(error = R.string.chat_changed))
            return@action
        }
        try {
            val cleanup = latest.end(choice) { path, body -> peer.post(path, body) }
            if (cleanup) onSuccess {
                android.widget.Toast.makeText(app, R.string.cleanup_pending, android.widget.Toast.LENGTH_LONG).show()
            }
        } catch (e: Exception) {
            publish(current.copy(error = if (e.message == "busy") R.string.chat_busy else R.string.chat_changed))
        }
    }

    fun transfer(selection: Selection) {
        if (!active || acting || transferring) return
        nav.selectedFile = null
        val request = selection.document
        val files = documents ?: return
        if (screen.library?.let { request.valid(it) } != true) return
        transferring = true
        files.transfer(selection) { success ->
            if (active && documents === files) {
                transferring = false
                if (success && request.record != null) {
                    android.widget.Toast.makeText(app, R.string.saved, android.widget.Toast.LENGTH_SHORT).show()
                }
                worker.execute {
                    if (device === files.peer) {
                        publish(current.copy(error = if (success) null else R.string.error_action))
                        refreshAfterAction()
                    }
                }
            }
        }
    }

    fun copyPicture(record: Record, room: Room) {
        if (copying == record.key) return
        val files = documents ?: return
        val page = nav.page ?: return
        val request = Document(room.id, room.device, record)
        pendingCopy = request
        // Rows may scroll away, and a preview dialog changes window focus
        // without pausing the activity. The page owns the copy until pause.
        viewModelScope.launch {
            try {
                copyImage(app, files, record) {
                    active && pendingCopy === request && documents === files && nav.page === page &&
                        screen.library?.let(request::valid) == true &&
                        screen.results?.file(record)?.ready == true
                }
            } finally {
                if (pendingCopy === request) pendingCopy = null
            }
        }
    }

    fun preview(record: Record, pixels: Int, show: (androidx.compose.ui.graphics.ImageBitmap?) -> Unit) =
        documents?.preview(record, pixels, show) ?: Runnable {}

    fun fetch(room: Room, record: Record) = action { peer, _ ->
        check(room.id == record.room && writable(room))
        peer.post(room.path + "/files/" + record.id + "/fetch", JSONObject().put("device", room.device))
    }

    fun acknowledgeMatch(page: Page.Pair, token: String) {
        if (!active || acting || nav.page !== page || screen.snapshot?.token != token ||
            !page.receipt.claim(token, focused)) return
        action { peer, snapshot ->
            check(snapshot.step == "matched" && token == snapshot.token)
            peer.acknowledgeMatch(token)
        }
    }

    fun add(history: String) = action { peer, snapshot ->
        require(history == "all" || history == "new")
        check(!snapshot.pending && !snapshot.pairing)
        peer.startAdd("KiteHop Android", history)
    }

    fun chooseComputer(owner: String, plan: RestorePlan, previous: OldComputer?, rooms: Set<String>) =
        action { peer, snapshot ->
            val chats = peer.get("/chats").rooms()
            val library = Library.read(chats, peer.get(chats.first().path + "/status"))
            check(snapshot.id == owner && library.self.id == owner && !library.removed && !snapshot.pairing)
            val path = library.main.path + "/restore"
            val latest = peer.get(path).restorePlans().single { it.replacement == plan.replacement }
            check(latest.state == plan.state && latest.replacement != owner)
            val body = JSONObject().put("device", owner).put("replacement", plan.replacement)
            if (previous == null) {
                check(plan.state == "choose" || plan.state == "complete")
                body.put("dismiss", true)
            } else {
                check(plan.state == "choose" && !latest.blocked && previous in latest.options)
                check(previous.rooms.containsAll(rooms) && library.peer(previous.id)?.online == false)
                check(rooms.all { library.room(it)?.writable == true })
                body.put("previous", previous.id).put("chats", JSONArray(rooms.toList()))
            }
            peer.post(path, body)
        }

    fun submitDigits(token: String, digits: String) = action { peer, snapshot ->
        check(snapshot.step == "digits" && token.isNotBlank() && token == snapshot.token)
        require(digits.matches(Regex("[0-9]{6}")))
        peer.submitDigits(token, digits)
    }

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
