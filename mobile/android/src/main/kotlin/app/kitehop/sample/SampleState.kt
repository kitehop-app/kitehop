package app.kitehop.sample

import org.json.JSONObject

internal object OpticalCode {
    private const val prefix = "kitehop:pair:1:"
    fun parse(raw: String): String? = raw.takeIf { it.startsWith(prefix) }
        ?.drop(prefix.length)?.takeIf { it.matches(Regex("[0-9]{6}")) }
    fun payload(digits: String): String = (prefix + digits).also { require(parse(it) == digits) }
}

internal data class Message(val id: String, val author: String, val text: String)

internal enum class QueryFailure { CANCELED, TIMEOUT, STORAGE, UNAVAILABLE }

// Retain the claim across recomposition and configuration changes. A failed
// acknowledgment is still a submission and must not be replayed.
internal class MatchReceipt {
    private var claimed = ""
    fun claim(token: String, focused: Boolean): Boolean {
        if (!focused || token.isBlank() || token == claimed) return false
        claimed = token
        return true
    }
}

internal data class Snapshot(
    val id: String,
    val port: Int,
    val grouped: Boolean,
    val online: Int,
    val pending: Boolean,
    val step: String,
    val code: String,
    val token: String,
    val error: String,
    val messages: List<Message>,
) {
    val pairing get() = step in listOf("connecting", "code", "confirm", "waiting_join", "digits", "matched")
    val queryFailure: QueryFailure?
        get() = if (!pending || error.isBlank()) null else when (error) {
            "canceled" -> QueryFailure.CANCELED
            "timeout" -> QueryFailure.TIMEOUT
            "storage" -> QueryFailure.STORAGE
            else -> QueryFailure.UNAVAILABLE
        }

    fun joinTarget(input: String): String {
        check(!grouped && !pairing)
        if (pending) {
            require(input.isEmpty())
            return ""
        }
        return input.trim().also { require(it.isNotEmpty()) }
    }

    fun receivedSince(baseline: Set<String>): Message? = messages.lastOrNull {
        it.author != id && it.id !in baseline && it.text.isNotBlank() && it.text.toByteArray().size <= 1024
    }

    fun matchesAfterReopen(next: Snapshot, target: Message): Boolean =
        id == next.id && target.author != id && target in messages && target in next.messages

    companion object {
        private val hexID = Regex("[a-f0-9]{64}")

        fun parse(raw: String): Snapshot {
            val obj = JSONObject(raw)
            val id = obj.getString("id")
            val port = obj.getInt("port")
            val step = obj.getString("step")
            require(id.matches(hexID) && port in 1..65535)
            val code = if (step == "code" || step == "confirm") obj.getString("code") else ""
            val token = when (step) {
                "confirm", "digits", "matched" -> (obj.opt("token") as? String).orEmpty()
                else -> ""
            }
            if (step == "code" || step == "confirm") require(code.matches(Regex("[0-9]{6}")))
            if (step == "confirm" || step == "digits") require(token.isNotBlank())
            val rows = obj.optJSONArray("messages")
            val messages = List(rows?.length() ?: 0) { i ->
                val row = requireNotNull(rows).getJSONObject(i)
                val message = Message(row.getString("id"), row.getString("author"), row.getString("text"))
                require(message.id.matches(hexID) && message.author.matches(hexID))
                message
            }
            return Snapshot(
                id, port, obj.getBoolean("grouped"), obj.getInt("online"), obj.getBoolean("pending"),
                step, code, token, obj.optString("error"), messages,
            )
        }
    }
}
