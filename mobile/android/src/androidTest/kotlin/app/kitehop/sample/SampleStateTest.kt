package app.kitehop.sample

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
        println("All six message, pairing and discovery checks passed.")
    }

    fun runAll() {
        onlyLiveRemoteTextCounts()
        reopenRequiresTheExactIdentityAndRecord()
        noConfirmationBeforeTheOldDeviceReportsAMatch()
        failedQueriesKeepTheOriginalPairing()
        onlyOnLinkDiscoveredPeersAreAccepted()
        manualDestinationsSurviveDiscoveryFailures()
    }

    private fun sample(
        step: String = "joined",
        token: String = "fresh",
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
}
