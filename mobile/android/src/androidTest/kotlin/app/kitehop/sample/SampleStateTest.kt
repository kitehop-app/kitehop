package app.kitehop.sample

import java.io.File
import java.io.InputStream
import java.io.InterruptedIOException
import java.nio.file.Files
import java.util.UUID
import java.util.concurrent.CountDownLatch
import java.util.concurrent.ExecutionException
import java.util.concurrent.TimeUnit
import java.net.Inet6Address
import java.net.InetAddress
import java.net.SocketException
import org.json.JSONArray
import org.json.JSONObject

object SampleStateTest {
    private val local = "1".repeat(64)
    private val other = "2".repeat(64)
    private val message = Message("3".repeat(64), other, "桌面 → Android\n42")

    @JvmStatic
    fun main(args: Array<String>) {
        runAll()
        println("Message, pairing, discovery, chat and foreground checks passed.")
    }

    fun runAll(scratch: File? = null) {
        check(OpticalCode.parse(OpticalCode.payload("000129")) == "000129")
        for (raw in listOf("123456", "kitehop:pair:2:000129", "kitehop:pair:1:１２３４５６", "kitehop:pair:1:123456\n")) {
            check(OpticalCode.parse(raw) == null)
        }
        val request = JSONObject().put("replacement", "a".repeat(64)).put("state", "choose")
        val decisions = JSONObject().put("requests", JSONArray().put(request))
        check(!decisions.restorePlans().single().blocked)
        request.put("reason", JSONObject.NULL)
        check(!decisions.restorePlans().single().blocked)
        request.put("reason", "offline")
        check(decisions.restorePlans().single().blocked)
        MessageMarkupTest.verify()
        onlyLiveRemoteTextCounts()
        reopenRequiresTheExactIdentityAndRecord()
        noConfirmationBeforeTheOldDeviceReportsAMatch()
        failedQueriesKeepTheOriginalPairing()
        onlyOnLinkDiscoveredPeersAreAccepted()
        manualDestinationsSurviveDiscoveryFailures()
        addPromptsAreBoundToTheAttempt()
        roomsStaySeparateAndAliasesAreLocal()
        closedChatsKeepReadAccessOnly()
        searchIsScopedAndUsesLocalDateBoundaries()
        pageThroughFilesByChatAndMessage()
        previewsOnlyRevealTheChosenDetails()
        clipboardWindowsFenceLateAndRepeatedChanges()
        clipboardFormatsAreBounded()
        imageClipboardOwnership()
        revisionsAndMessageOrderDoNotDependOnTimestamps()
        displayAcknowledgmentsAreNeverReplayed()
        attachmentsCancelWithoutHoldingTheNextSession(scratch)
    }

    private fun sample(
        step: String = "joined",
        token: String? = "fresh",
        code: String = "012345",
        error: String = "",
    ): Snapshot {
        val row = JSONObject().put("id", message.id).put("author", other).put("text", message.text)
        val data = JSONObject().put("id", local).put("port", 45873).put("online", 1)
            .put("grouped", step == "joined").put("pending", step == "waiting")
            .put("step", step).put("token", token).put("code", code).put("error", error)
            .put("messages", JSONArray().put(row))
        return Snapshot.parse(data.toString())
    }

    private fun onlyLiveRemoteTextCounts() {
        val state = sample()
        check(state.receivedSince(emptySet()) == message)
        check(state.copy(online = 0).receivedSince(emptySet()) == message)
        check(state.receivedSince(setOf(message.id)) == null)
        check(state.copy(messages = listOf(message.copy(author = local))).receivedSince(emptySet()) == null)
        check(state.copy(messages = listOf(message.copy(text = "测".repeat(342)))).receivedSince(emptySet()) == null)
    }

    private fun reopenRequiresTheExactIdentityAndRecord() {
        val state = sample()
        check(state.matchesAfterReopen(sample(), message))
        check(!state.matchesAfterReopen(state.copy(id = other), message))
        check(!state.matchesAfterReopen(state.copy(messages = emptyList()), message))
        for (changed in listOf(message.copy(text = "different"), message.copy(id = local), message.copy(author = local))) {
            check(!state.matchesAfterReopen(state.copy(messages = listOf(changed)), message))
        }
    }

    private fun failedQueriesKeepTheOriginalPairing() {
        check(sample("waiting").queryFailure == null)
        for ((code, failure) in mapOf(
            "timeout" to QueryFailure.TIMEOUT,
            "canceled" to QueryFailure.CANCELED,
            "storage" to QueryFailure.STORAGE,
            "unavailable" to QueryFailure.UNAVAILABLE,
            "unknown details" to QueryFailure.UNAVAILABLE,
        )) {
            val state = sample("waiting", error = code)
            check(state.queryFailure == failure)
            check(state.pending && !state.pairing && state.code.isEmpty() && state.token.isEmpty())
            check(state.joinTarget("").isEmpty())
            check(runCatching { state.joinTarget("other.local:45873") }.exceptionOrNull() is IllegalArgumentException)
        }
    }

    private fun onlyOnLinkDiscoveredPeersAreAccepted() {
        fun ip(literal: String) = InetAddress.getByName(literal)
        val subnet = LocalSubnet(ip("192.168.1.2"), 26, 7)
        check(subnet.contains(ip("192.168.1.10")))
        for (bad in listOf("192.168.1.0", "192.168.1.2", "192.168.1.63", "192.168.1.64",
            "198.51.100.1", "255.255.255.255", "127.0.0.1", "224.0.0.251", "0.0.0.0")) {
            check(!subnet.contains(ip(bad)))
        }
        val scoped = LocalSubnet(ip("fe80::2"), 64, 7)
        val peer = ip("fe80::1")
        check(!scoped.contains(peer))
        check(scoped.contains(Inet6Address.getByAddress(null, peer.address, 7)))
        check(!scoped.contains(Inet6Address.getByAddress(null, peer.address, 8)))
        val ipv6 = LocalSubnet(ip("fd00:12::2"), 64, 7)
        check(ipv6.contains(ip("fd00:12::3")))
        check(!ipv6.contains(ip("2001:db8::1")))
        check(!ipv6.contains(ip("ff02::1")))
        val services = NearbyAddresses()
        val networks = LocalSubnet.readEach(listOf(subnet, null, scoped, ipv6)) {
            listOf(it ?: throw SocketException("interface disconnected"))
        }
        check(networks == listOf(subnet, scoped, ipv6))
        repeat(70) { services.replace("invalid$it", listOf(ip("198.51.100.1")), 1234, networks) }
        services.replace("local", listOf(ip("192.168.1.10"), ip("198.51.100.1")), 1234, networks)
        check(services.addresses(networks) == listOf("192.168.1.10:1234"))
        check(services.addresses(listOf(ipv6)).isEmpty())
        check(services.addresses(networks).isEmpty())
    }

    private fun manualDestinationsSurviveDiscoveryFailures() {
        val updates = mutableListOf<String>()
        fun apply(addresses: String) {
            updates += addresses
            require("bad" !in addresses)
        }
        val manual = "198.51.100.10:45873"
        check(!setTargets(listOf("bad"), manual, ::apply))
        check(updates.last() == manual)
        check(runCatching { setTargets(listOf("192.168.1.10:1234"), "bad", ::apply) }.isFailure)
        check(setTargets(emptyList(), manual, ::apply))
        check(updates.last() == manual)
        check(!setTargets(listOf("bad"), "", ::apply))
        check(updates.last().isEmpty())
    }

    private fun noConfirmationBeforeTheOldDeviceReportsAMatch() {
        check(sample("code").token.isEmpty())
        check(sample("code").code == "012345")
        check(sample("confirm").token == "fresh")
        check(runCatching { sample("confirm", token = "") }.exceptionOrNull() is IllegalArgumentException)
        check(runCatching { sample("confirm", code = "12345") }.exceptionOrNull() is IllegalArgumentException)
        for (phase in listOf("idle", "waiting", "failed", "joined")) {
            check(sample(phase).token.isEmpty())
            check(sample(phase).code.isEmpty())
        }
    }
    private fun addPromptsAreBoundToTheAttempt() {
        for (step in listOf("waiting_join", "digits", "matched")) {
            val snapshot = sample(step)
            check(snapshot.pairing && snapshot.code.isEmpty())
            check(runCatching { snapshot.joinTarget("host:1234") }.isFailure)
        }
        check(sample("digits").token == "fresh")
        check(runCatching { sample("digits", token = "") }.isFailure)
        check(sample("matched").token == "fresh")
        check(sample("matched", token = "").token.isEmpty())
        check(!sample("added").pairing && sample("added").token.isEmpty())
    }

    private val mainID = "a".repeat(32)
    private val customID = "b".repeat(32)
    private fun chat(id: String): JSONObject = JSONObject()
        .put("id", id).put("device", local).put("primary", id == mainID)
        .put("name", "Room").put("icon", "home").put("grouped", true)
    private fun status(): JSONObject {
        fun peer(id: String, current: Boolean = true) = JSONObject().put("id", id)
            .put("name", if (id == local) "Phone" else "Laptop").put("original_name", "Device")
            .put("online", false).put("current", current).put("removed", !current)
        return JSONObject().put("id", local).put("devices", JSONArray()
            .put(peer(local)).put(peer(other)).put(peer("4".repeat(64), false)))
    }

    private fun roomsStaySeparateAndAliasesAreLocal() {
        val joining = chat(customID).put("incoming", true).room()
        check(joining.incoming && !joining.available)
        val incoming = chat(customID).put("pending_devices", JSONArray().put(other))
        val rooms = JSONObject().put("chats", JSONArray().put(incoming).put(chat(mainID))).rooms()
        val library = Library.read(rooms, status())
        val custom = rooms.last()
        check(library.main.id == mainID && custom.id == customID)
        check(library.main.includes(other) && !custom.includes(other) && !custom.canInvite(other))
        check(library.self.id == local && library.paired.single().id == other)
        check(library.paired.single().original == "Device")
        check(library.validAlias(local, "📱".repeat(24)) && !library.validAlias(local, "📱".repeat(25)))
        for (v in listOf(" ", "LAPTOP", "Ｌａｐｔｏｐ", "foo\u202ebar", "a\nb"))
            check(!library.validAlias(local, v))
        val invalid = JSONArray().put(chat(mainID)).put(chat(mainID))
        check(runCatching { JSONObject().put("chats", invalid).rooms() }.isFailure)
        check(runCatching { chat("bad/route").room() }.isFailure)
    }

    private fun closedChatsKeepReadAccessOnly() {
        val member = chat(customID).put("can_dissolve", true).room()
        val restricted = chat(customID).room()
        val closed = chat(customID).put("dissolved", true).put("can_dissolve", true).room()
        for (blocked in listOf(chat(mainID).put("can_dissolve", true).room(),
            member.copy(incoming = true), member.copy(grouped = false), member.copy(pairing = true))) {
            check(ChatAction.entries.none(blocked::allows))
        }
        check(member.allows(ChatAction.Dissolve) && member.allows(ChatAction.Leave))
        check(restricted.allows(ChatAction.Leave) && !restricted.allows(ChatAction.Dissolve))
        check(closed.available && !closed.writable && !closed.canInvite(other))
        check(closed.allows(ChatAction.Leave) && !closed.allows(ChatAction.Dissolve))
        check(Query(customID).path(closed) == "/chats/$customID/history?limit=50")
        check(runCatching { chat(mainID).put("dissolved", true).room() }.isFailure)
        check(runCatching { chat(customID).put("dissolved", "true").room() }.isFailure)
        check(runCatching { chat(customID).put("can_dissolve", "true").room() }.isFailure)
        val sent = mutableListOf<String>()
        fun post(path: String, body: JSONObject): JSONObject {
            sent += path
            check(body.length() == 1 && body.getString("device") == local)
            return if (path.endsWith("/leave")) JSONObject().put("cleanup", true) else JSONObject()
        }
        check(runCatching { restricted.end(ChatAction.Dissolve, ::post) }.isFailure)
        check(!member.end(ChatAction.Dissolve, ::post))
        check(closed.end(ChatAction.Leave, ::post))
        check(sent == listOf("/chats/$customID/dissolve", "/chats/$customID/leave"))
    }

    private fun searchIsScopedAndUsesLocalDateBoundaries() {
        val query = Query(customID, "A&B + 世界", Category.Media, java.time.LocalDate.of(2024, 10, 6))
        val room = chat(customID).room()
        val path = query.path(room, message.id, java.time.ZoneId.of("Australia/Sydney"))
        check(path.startsWith("/chats/$customID/history?limit=50&before=${message.id}"))
        check("q=A%26B+%2B+%E4%B8%96%E7%95%8C&kind=media" in path)
        val start = path.substringAfter("&from=").substringBefore('&').toLong()
        val end = path.substringAfter("&to=").toLong()
        check(end - start == 23 * 3600_000L)
        check(runCatching { query.path(chat(mainID).room()) }.isFailure)
        check("kind=" !in query.copy(category = null).path(room))
        check("from=" !in query.copy(day = null).path(room))
    }

    private fun pageThroughFilesByChatAndMessage() {
        fun page(id: String, older: Boolean = false): Batch {
            val room = chat(id).room()
            val previous = if (older) page(id) else null
            val item = JSONObject().put("id", if (older) local else message.id)
                .put("file", "../demo.pdf").put("time_ms", if (older) 100 else 200)
                .put("author", other)
            return readBatch(room, Query(null), previous) { path ->
                when (path) {
                    "/chats/$id/status" -> status()
                    "/chats/$id/files" -> JSONObject().put("device", local).put("files", JSONArray().put(JSONObject()
                        .put("id", message.id).put("size", 12).put("state", "ready").put("complete", true)))
                    else -> {
                        check(path == "/chats/$id/history?limit=50" + if (older) "&before=${message.id}" else "")
                        JSONObject().put("messages", JSONArray().put(item)).put("more", !older)
                    }
                }
            }
        }
        val feed = Results(Query(null), mapOf(mainID to page(mainID), customID to page(customID, true)))
        check(feed.more && feed.rows.size == 3 && feed.rows.distinctBy { it.key }.size == 3)
        check(feed.rows.last().room == customID && feed.rows.last().time == 100L)
        check(feed.file(feed.rows.first()) == FileInfo(12, true, "ready"))
        check(feed.batches.getValue(customID).pages == 2)
        check(runCatching {
            readFiles(chat(mainID).room(), feed.rows) { JSONObject().put("device", other) }
        }.isFailure)
        check(feed.author(feed.rows.first()) == "Laptop" && feed.rows.first().file == "demo.pdf")
        check(fileLabel("x\\..") == "" && fileLabel("folder\\doc\u202e.pdf") == "doc.pdf")
    }

    private fun previewsOnlyRevealTheChosenDetails() {
        val empty = Library.read(listOf(chat(mainID).room(), chat(customID).room()), status())
        check(empty.preview == Preview.Source)
        check(Preview.parse("unexpected") == Preview.Hidden)
        fun level(prefs: JSONObject) = Library.read(empty.rooms, status().put("preferences", prefs)).preview
        check(level(JSONObject()) == Preview.Source)
        check(level(JSONObject().put("preview", JSONObject.NULL)) == Preview.Source)
        check(level(JSONObject().put("preview", "private")) == Preview.Hidden)
        check(level(JSONObject().put("preview", false)) == Preview.Hidden)
        val room = empty.rooms.last()
        val notes = Notices()
        fun incoming(time: Long, author: String = other, preview: Preview = Preview.Source): Library {
            val item = Record(room.id, time.toString().padStart(64, '0'), author, time, "body", "report.pdf")
            return empty.copy(rooms = listOf(empty.main, room.copy(latest = item, lastAuthor = "Laptop")),
                preview = preview)
        }
        notes.reset(100)
        check(notes.accept(incoming(80), null) == null)
        check(notes.accept(incoming(90), null) == null)
        check(notes.accept(incoming(101, local), null) == null)
        check(notes.accept(incoming(102), customID) == null)
        check(notes.accept(incoming(102), null) == null)
        val source = requireNotNull(notes.accept(incoming(103), mainID))
        check(source.room == customID && source.source == "Laptop" && source.text == null)
        val hidden = requireNotNull(notes.accept(incoming(104, preview = Preview.Hidden), null))
        check(hidden.source == null && hidden.text == null)
        val full = requireNotNull(notes.accept(incoming(105, preview = Preview.Full), null))
        check(full.source == "Laptop" && full.text == "report.pdf · body")
        check(notes.accept(incoming(104), null) == null)
        notes.reset(120)
        check(notes.accept(incoming(110), null) == null)
        check(notes.accept(incoming(119), null) == null)
        check(notes.accept(incoming(121), null) != null)
        val tie = incoming(121).rooms.last()
        val high = tie.copy(latest = requireNotNull(tie.latest).copy(id = other))
        check(notes.accept(empty.copy(rooms = listOf(high)), null) != null)
        check(notes.accept(incoming(121), null) == null)
        check(notes.accept(empty.copy(rooms = listOf(high)), null) == null)
        val dissolved = incoming(130).rooms.last().copy(dissolved = true)
        check(notes.accept(empty.copy(rooms = listOf(dissolved)), null) == null)
    }

    private fun clipboardWindowsFenceLateAndRepeatedChanges() {
        val board = ClipWindow(100, 93)
        check(board.changed(93, false) == null && board.changed(99, false) == null)
        val first = requireNotNull(board.changed(101, false))
        check(board.changed(101, false) == null)
        check(board.incoming(first) == null)
        val second = requireNotNull(board.changed(102, false))
        board.sent(first)
        check(!board.current(first) && !board.canTake(second))
        board.sent(second)
        val remote = requireNotNull(board.incoming(second))
        check(!board.unchanged(remote, 103))
        check(board.unchanged(remote, 102))
        board.written(104)
        check(board.changed(104, false) == null && board.changed(105, true) == null)
        val cleared = requireNotNull(board.changed(0, false))
        check(!board.unchanged(remote, 0))
        board.sent(cleared)
        val late = requireNotNull(board.incoming(cleared))
        board.close()
        check(!board.current(late) && board.incoming(late) == null && board.changed(106, false) == null)
        val next = ClipWindow(120, 106)
        check(next.changed(106, false) == null && next.changed(121, false) != null)
    }

    private fun imageClipboardOwnership() {
        val manual = ImageToken("one", manual = true)
        val incoming = ImageToken("two", manual = false)
        check(manual.canRelay("one") && !manual.canRelay("two") && !manual.canRelay(null))
        check(!incoming.canRelay("two") && !incoming.canRelay("one") && !incoming.canRelay(null))
        check(!manual.superseded("one", known = true))
        check(!manual.superseded(null, known = false)) // Reader lost focus during the callback.
        check(manual.superseded(null, known = true)) // Returned with clipboard cleared.
        check(manual.superseded("two", known = true))
        check(incoming.superseded("one", known = true))
    }

    private fun clipboardFormatsAreBounded() {
        check(!validCopy(null) && !validCopy(byteArrayOf(0)) && !validCopy(byteArrayOf(0, 1)))
        check(!validCopy(byteArrayOf(1)) && !validCopy(byteArrayOf(3, 1)))
        check(validCopy(byteArrayOf(1, 42)) && validCopy(byteArrayOf(2, 42)))
        check(!validCopy(ByteArray(MAX_TEXT + 2).also { it[0] = 1 }))
        val large = byteArrayOf(1) + "x".repeat(600 * 1024).toByteArray()
        check(validCopy(large) && receivedText(large) == null)
        check(receivedText(byteArrayOf(1) + "small".toByteArray()) == "small")
        check(relayText("") == null && relayText("a\u0000b") == null)
        check(relayText("测".repeat(MAX_TEXT / 3 + 1)) == null)
        check(requireNotNull(relayText("A测")).contentEquals("A测".toByteArray()))
    }

    private fun revisionsAndMessageOrderDoNotDependOnTimestamps() {
        val json = chat(customID)
        val initial = json.room()
        val changed = json.put("revision", 42L).room()
        check(initial.revision == 0L && changed.revision == 42L)
        check(initial.latest == changed.latest && initial != changed)
        val older = Record(customID, local, other, 100, "first", "")
        val newer = older.copy(id = other, text = "second")
        val batch = Batch(listOf(older, newer), false, emptyMap(), emptyMap(), 1)
        check(Results(Query(customID), mapOf(customID to batch)).rows == listOf(newer, older))
        for (state in listOf("waiting", "downloading")) check(FileInfo(2, false, state).transferring)
        check(!FileInfo(2, false, "manual").transferring)
    }

    private fun displayAcknowledgmentsAreNeverReplayed() {
        check(sample("matched", token = null).token.isEmpty())
        check(runCatching { sample("digits", token = null) }.isFailure)
        check(runCatching { sample("confirm", token = null) }.isFailure)
        val receipt = MatchReceipt()
        var submissions = 0
        check(!receipt.claim("single", focused = false))
        repeat(5) {
            if (receipt.claim("single", focused = true)) runCatching {
                submissions++
                error("Unavailable")
            }
        }
        check(submissions == 1 && !receipt.claim("", true) && receipt.claim("next", true))
    }

    private fun attachmentsCancelWithoutHoldingTheNextSession(scratch: File?) {
        val cache = if (scratch == null) Files.createTempDirectory("attachments").toFile()
            else Files.createTempDirectory(scratch.toPath(), "attachments").toFile()
        val old = TransferFiles(cache)
        val next = TransferFiles(cache)
        val waiting = CountDownLatch(1)
        val unblock = CountDownLatch(1)
        try {
            val abandoned = File(cache, "kh-transfer-" + UUID.randomUUID()).apply { writeText("orphan") }
            val unrelated = File(cache, "kh-transfer-unrelated").apply { writeText("keep") }
            TransferFiles.clean(cache)
            check(!abandoned.exists() && unrelated.readText() == "keep")
            check(runCatching { old.staged { it.writeText("temporary"); error("failed") } }.isFailure)
            check(cache.listFiles()?.single() == unrelated)

            // Simulate a multi-gigabyte stream without allocating its contents.
            // Hold a provider read through cancellation, even if it is interrupted.
            val input = object : InputStream() {
                var left = 12_000_000_000L
                override fun read(): Int = error("Expected a bulk read")
                override fun read(bytes: ByteArray, offset: Int, length: Int): Int {
                    if (left == 0L) return -1
                    if (left < 12_000_000_000L) {
                        waiting.countDown()
                        while (true) {
                            try {
                                check(unblock.await(10, TimeUnit.SECONDS))
                                break
                            } catch (_: InterruptedException) {
                                // This provider ignores cancellation until the read returns.
                            }
                        }
                    }
                    val n = minOf(length.toLong(), left).toInt()
                    left -= n
                    return n
                }
            }
            val upload = old.uploads.submit {
                old.staged { file ->
                    file.outputStream().use { old.copy(input, it, 20_000_000_000L) }
                    old.checkActive()
                    error("Canceled upload reached send")
                }
            }
            check(waiting.await(5, TimeUnit.SECONDS))
            TransferFiles.clean(cache)
            check(cache.listFiles()?.size == 2)
            check(old.previews.submit<Boolean> { true }.get(5, TimeUnit.SECONDS))
            old.close()
            TransferFiles.clean(cache)
            check(cache.listFiles()?.single() == unrelated)
            check(next.uploads.submit<String> {
                next.staged { it.writeText("new"); it.readText() }
            }.get(5, TimeUnit.SECONDS) == "new")
            unblock.countDown()
            val failure = runCatching { upload.get(5, TimeUnit.SECONDS) }.exceptionOrNull()
            check(failure is ExecutionException && failure.cause is InterruptedIOException)
            check(input.left > 11_999_000_000L && cache.listFiles()?.single() == unrelated)
        } finally {
            unblock.countDown()
            old.close()
            next.close()
            check(cache.deleteRecursively())
        }
    }
}
