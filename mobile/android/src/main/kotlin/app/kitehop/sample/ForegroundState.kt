package app.kitehop.sample

internal enum class Preview(val value: String) {
    Hidden("private"), Source("source"), Full("full");

    companion object {
        fun parse(value: String?) = if (value == null) Source
            else entries.firstOrNull { it.value == value } ?: Hidden
    }
}

internal data class Notice(val room: String, val id: String, val source: String?, val text: String?)

// Track only per-room positions. Joining a chat, changing its name or
// deleting its newest message must not redisplay an old notification.
internal class Notices {
    private data class Head(val device: String, val time: Long, val id: String)
    private var heads = emptyMap<String, Head>()
    private var since = 0L

    fun reset(at: Long) {
        since = at
        heads = emptyMap()
    }

    fun accept(library: Library, visible: String?): Notice? {
        var candidate: Room? = null
        val next = mutableMapOf<String, Head>()
        for (room in library.rooms.filter { it.writable }) {
            val item = room.latest
            val seen = heads[room.id]?.takeIf { it.device == room.device }
            // The history cursor orders equal timestamps by descending ID.
            // A lower ID at the same time is a rollback of the visible head.
            if (seen != null && (item == null || item.time < seen.time ||
                    item.time == seen.time && item.id <= seen.id)) {
                next[room.id] = seen
                continue
            }
            next[room.id] = Head(room.device, item?.time ?: 0L, item?.id.orEmpty())
            if (seen == null || item == null || item.time < since || room.id == visible ||
                item.author == room.device) continue
            if (item.time > (candidate?.latest?.time ?: 0L)) candidate = room
        }
        heads = next
        val room = candidate ?: return null
        val item = room.latest ?: return null
        val source = if (library.preview == Preview.Hidden) null else room.lastAuthor
        val text = if (library.preview == Preview.Full) {
            listOf(item.file, item.text).filter { it.isNotBlank() }.joinToString(" · ")
        } else null
        return Notice(room.id, item.id, source, text)
    }
}

internal const val MAX_TEXT = 1 shl 20
internal const val MAX_PNG = 4 shl 20

internal fun validCopy(payload: ByteArray?): Boolean {
    if (payload == null || payload.size < 2) return false
    return when (payload[0].toInt()) {
        1 -> payload.size <= MAX_TEXT + 1
        2 -> payload.size <= MAX_PNG + 1
        else -> false
    }
}

// Leave room for the rest of the parcel and concurrent Binder calls.
// The wire uses UTF-8, but Android parcels a String as UTF-16.
internal fun receivedText(payload: ByteArray): String? =
    String(payload, 1, payload.size - 1, Charsets.UTF_8).takeIf { it.length <= 256 * 1024 }

internal fun relayText(text: String): ByteArray? {
    if (text.isEmpty() || text.length > MAX_TEXT || '\u0000' in text) return null
    return text.toByteArray().takeIf { it.size <= MAX_TEXT }
}

// The marker is unique per clipboard write. A temporarily inaccessible
// description during a focus transition is not evidence of replacement.
internal class ImageToken(val id: String, private val manual: Boolean) {
    fun superseded(observed: String?, known: Boolean) = known && observed != id
    fun canRelay(observed: String?) = manual && observed == id
}

// One instance per focus interval. Tickets invalidate work already queued
// on either side of the main thread, including a slow image provider.
internal class ClipWindow(private val since: Long, private var observed: Long) {
    @Volatile var active = true
        private set
    @Volatile var revision = 0L
        private set

    private var localPending = false

    @Synchronized fun changed(stamp: Long, ours: Boolean): Long? {
        if (!active || stamp == observed || stamp != 0L && stamp <= since) return null
        observed = stamp
        if (ours) return null
        localPending = true
        return ++revision
    }

    fun current(ticket: Long) = active && ticket == revision

    @Synchronized fun sent(ticket: Long) {
        if (current(ticket)) localPending = false
    }

    @Synchronized fun canTake(ticket: Long) = current(ticket) && !localPending
    @Synchronized fun incoming(ticket: Long): Long? {
        if (!canTake(ticket)) return null
        return ++revision
    }

    @Synchronized fun unchanged(ticket: Long, stamp: Long) = current(ticket) && stamp == observed
    @Synchronized fun written(stamp: Long) { observed = stamp }
    @Synchronized fun close() { active = false }
}
