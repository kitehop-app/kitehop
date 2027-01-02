package app.kitehop.sample

import org.json.JSONObject
import java.net.URLEncoder
import java.text.Normalizer
import java.time.LocalDate
import java.time.ZoneId

internal data class Peer(val id: String, val name: String, val original: String, val online: Boolean)
internal enum class ChatAction(val route: String) { Leave("leave"), Dissolve("dissolve") }
internal data class Room(
    val id: String, val device: String, val primary: Boolean, val name: String, val icon: String,
    val grouped: Boolean, val incoming: Boolean, val members: Set<String>, val pending: Set<String>,
    val latest: Record?, val lastAuthor: String, val revision: Long,
    val dissolved: Boolean, private val canDissolve: Boolean, private val pairing: Boolean,
) {
    val available get() = grouped && !incoming
    val writable get() = available && !dissolved
    val draftKey get() = "$id/$device"
    val path get() = "/chats/$id"
    fun includes(peer: String) = !dissolved && (primary || peer in members)
    fun canInvite(peer: String) = writable && !includes(peer) && peer !in pending
    fun allows(action: ChatAction) = available && !primary && !pairing &&
        (action == ChatAction.Leave || !dissolved && canDissolve)
    fun end(action: ChatAction, post: (String, JSONObject) -> JSONObject): Boolean {
        require(allows(action))
        val response = post("$path/${action.route}", JSONObject().put("device", device))
        require(!response.has("error"))
        return response.flag("cleanup")
    }
}

internal data class Record(
    val room: String, val id: String, val author: String, val time: Long, val text: String, val file: String,
) {
    val key get() = "$room/$id"
}

internal data class FileInfo(val size: Long?, val ready: Boolean, val status: String) {
    val transferring get() = status == "downloading" || status == "waiting"
}

internal data class Library(
    val rooms: List<Room>, val self: Peer, val paired: List<Peer>, val removed: Boolean,
    val preview: Preview,
) {
    val main get() = rooms.first()
    val peers get() = listOf(self) + paired
    fun room(id: String) = rooms.firstOrNull { it.id == id }
    fun peer(id: String) = peers.firstOrNull { it.id == id }
    fun label(peer: Peer): String = if (peers.count { it.name == peer.name } > 1)
        peer.name + " · " + peer.id.take(10) else peer.name
    fun validAlias(id: String, input: String): Boolean {
        val name = input.trim()
        fun key(text: String) = Normalizer.normalize(text.trim(), Normalizer.Form.NFKC).lowercase()
        return name.isNotEmpty() && name.codePointCount(0, name.length) <= 24 && name == clean(name) &&
            peers.none { it.id != id && key(it.name) == key(name) }
    }

    companion object {
        fun read(rooms: List<Room>, status: JSONObject): Library {
            val self = status.deviceId("id")
            require(rooms.first().device == self)
            val all = status.rows("devices")
            val me = all.firstOrNull { it.getString("id") == self } ?: status
            val active = all.filter {
                it.optBoolean("current") && !it.optBoolean("removed") && it.getString("id") != self
            }
            return Library(rooms, me.peer(), active.map { it.peer() }, status.optBoolean("removed"),
                Preview.parse(status.optJSONObject("preferences")?.takeUnless { it.isNull("preview") }?.optString("preview")))
        }
    }
}

internal fun JSONObject.rows(field: String): List<JSONObject> {
    val rows = optJSONArray(field) ?: return emptyList()
    return List(rows.length()) { rows.getJSONObject(it) }
}

private val id64 = Regex("[0-9a-f]{64}")
private val roomId = Regex("[0-9a-f]{32}")
private val controls = Regex("[\\p{Cc}\\p{Cf}]")
internal fun clean(text: String): String = text.replace(controls, "").trim()
internal fun fileLabel(name: String): String =
    clean(name.substringAfterLast('/').substringAfterLast('\\')).takeUnless { it == "." || it == ".." }.orEmpty()

private fun JSONObject.deviceId(field: String) = getString(field).also { require(id64.matches(it)) }
private fun JSONObject.flag(field: String) = if (has(field)) get(field) as Boolean else false
private fun JSONObject.peer(): Peer {
    val id = deviceId("id")
    val name = clean(optString("name")).ifBlank { id.take(12) }
    return Peer(id, name, clean(optString("original_name")).ifBlank { name }, optBoolean("online"))
}

private fun JSONObject.ids(field: String): Set<String> {
    val values = optJSONArray(field) ?: return emptySet()
    return (0 until values.length()).map { values.getString(it).also { id -> require(id64.matches(id)) } }.toSet()
}

internal fun JSONObject.record(room: String): Record {
    val raw = optString("file")
    return Record(room, deviceId("id"), deviceId("author"), getLong("time_ms"), optString("text"),
        if (raw.isEmpty()) "" else fileLabel(raw).ifBlank { "attachment" })
}

internal fun JSONObject.room(): Room {
    val id = getString("id").also { require(roomId.matches(it)) }
    return Room(id, deviceId("device"), getBoolean("primary"), clean(getString("name")), optString("icon"),
        getBoolean("grouped"), optBoolean("incoming"), ids("members"), ids("pending_devices"),
        optJSONObject("last_message")?.record(id), clean(optString("author_name")), optLong("revision"),
        flag("dissolved"), flag("can_dissolve"), flag("pending")).also { require(!it.primary || !it.dissolved) }
}

internal fun JSONObject.rooms(): List<Room> {
    val rooms = rows("chats").map { it.room() }
    require(rooms.count { it.primary } == 1 && rooms.distinctBy { it.id }.size == rooms.size)
    return rooms.sortedWith(compareByDescending<Room> { it.primary }.thenByDescending { it.latest?.time })
}

internal enum class Category(val value: String) { File("file"), Media("media"), Link("link"), Music("music") }

internal data class Query(
    val scope: String?, val term: String = "", val category: Category? = null, val day: LocalDate? = null,
) {
    fun path(room: Room, before: String? = null, zone: ZoneId = ZoneId.systemDefault()): String = buildString {
        require(scope == null || scope == room.id)
        append(room.path).append("/history?limit=50")
        if (before != null) {
            require(id64.matches(before))
            append("&before=").append(before)
        }
        if (term.isNotBlank()) append("&q=").append(URLEncoder.encode(term.trim(), "UTF-8"))
        if (category != null) append("&kind=").append(category.value)
        if (day != null) {
            append("&from=").append(day.atStartOfDay(zone).toInstant().toEpochMilli())
            append("&to=").append(day.plusDays(1).atStartOfDay(zone).toInstant().toEpochMilli())
        }
    }
}

internal data class Batch(
    val records: List<Record>, val more: Boolean, val authors: Map<String, String>, val files: Map<String, FileInfo>,
    val pages: Int,
) {
    val transferring get() = files.values.any { it.transferring }
}

internal data class Results(val query: Query, val batches: Map<String, Batch>) {
    val rows = batches.values.flatMap { it.records.asReversed() }.sortedByDescending { it.time }
    val more = batches.values.any { it.more }
    fun file(item: Record) = batches[item.room]?.files?.get(item.id)
    fun author(item: Record) = batches[item.room]?.authors?.get(item.author) ?: item.author.take(12)
}

internal fun readFiles(room: Room, records: List<Record>, read: (String) -> JSONObject): Map<String, FileInfo> {
    val ids = records.filter { it.file.isNotEmpty() }.mapTo(hashSetOf()) { it.id }
    if (ids.isEmpty()) return emptyMap()
    val response = read(room.path + "/files")
    require(response.deviceId("device") == room.device)
    return response.rows("files").filter { it.optString("id") in ids }.associate {
        it.deviceId("id") to FileInfo(if (it.isNull("size")) null else it.getLong("size"),
            it.getBoolean("complete") && !it.optBoolean("cleared"), it.getString("state"))
    }
}

// Loading older records extends the current window. A refresh re-reads that
// same window so a removed message disappears without losing earlier pages.
internal fun readBatch(room: Room, query: Query, previous: Batch?, pages: Int = 1,
                       read: (String) -> JSONObject): Batch {
    if (previous != null && !previous.more) return previous
    val chunks = ArrayList<List<Record>>()
    var before = previous?.records?.firstOrNull()?.id
    var more: Boolean
    do {
        val result = read(query.path(room, before))
        val rows = result.rows("messages").map { it.record(room.id) }
        more = result.getBoolean("more")
        require(!more || rows.isNotEmpty())
        chunks.add(rows)
        before = rows.firstOrNull()?.id
    } while (more && chunks.size < pages)
    val records = (chunks.asReversed().flatten() + previous?.records.orEmpty()).distinctBy { it.id }
    val status = read(room.path + "/status")
    require(status.deviceId("id") == room.device)
    val authors = status.rows("devices").associate { it.deviceId("id") to it.peer().name }
    return Batch(records, more, authors, readFiles(room, records, read), (previous?.pages ?: 0) + chunks.size)
}

internal data class OldComputer(val id: String, val rooms: Set<String>)
internal data class RestorePlan(val replacement: String, val state: String, val blocked: Boolean,
                                val options: List<OldComputer>)

internal fun JSONObject.restorePlans() = rows("requests").map { item ->
    val choices = item.rows("options").map { prior ->
        OldComputer(prior.deviceId("device"), prior.rows("chats").map {
            it.getString("id").also { id -> require(roomId.matches(id)) }
        }.toSet())
    }
    RestorePlan(item.deviceId("replacement"), item.getString("state"),
        !item.isNull("reason") && item.optString("reason").isNotEmpty(), choices.sortedBy { it.id })
}
