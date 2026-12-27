package app.kitehop.sample

import java.net.Inet4Address
import java.net.Inet6Address
import java.net.InetAddress
import java.net.NetworkInterface
import java.util.Collections

// An NSD record is not proof that its advertised destination is on-link.
// Only a numeric address on a currently attached multicast network qualifies.
internal data class LocalSubnet(val host: InetAddress, val prefix: Int, val index: Int) {
    fun contains(ip: InetAddress): Boolean {
        val local = host.address
        val remote = ip.address
        if (local.size != remote.size || prefix !in 1..local.size * 8 ||
            ip == host || ip.isLoopbackAddress || ip.isAnyLocalAddress || ip.isMulticastAddress
        ) return false
        when (ip) {
            is Inet4Address -> if ((remote[0].toInt() and 255) !in 1..223) return false
            is Inet6Address -> {
                if (ip.isIPv4CompatibleAddress || (ip.isLinkLocalAddress && ip.scopeId == 0)) return false
                if (ip.scopeId != 0 && ip.scopeId != index) return false
                if (remote.take(10).all { it == 0.toByte() } &&
                    remote[10] == (-1).toByte() && remote[11] == (-1).toByte()
                ) return false
            }
            else -> return false
        }
        var network = true
        var broadcast = true
        for (i in remote.indices) {
            val hostMask = 255 ushr (prefix - i * 8).coerceIn(0, 8)
            val bits = remote[i].toInt() and 255
            if ((bits xor local[i].toInt()) and (255 xor hostMask) != 0) return false
            network = network && bits and hostMask == 0
            broadcast = broadcast && bits and hostMask == hostMask
        }
        return ip !is Inet4Address || prefix >= 31 || (!network && !broadcast)
    }

    companion object {
        fun current(): List<LocalSubnet> {
            val networks = try {
                Collections.list(NetworkInterface.getNetworkInterfaces())
            } catch (_: Exception) {
                return emptyList()
            }
            return readEach(networks) { network ->
                if (!network.isUp || !network.supportsMulticast() || network.isLoopback || network.isPointToPoint) {
                    return@readEach emptyList()
                }
                network.interfaceAddresses.mapNotNull {
                    val address = it.address ?: return@mapNotNull null
                    LocalSubnet(address, it.networkPrefixLength.toInt(), network.index)
                }
            }
        }

        // An interface can disappear between enumeration and inspection.
        fun <T> readEach(interfaces: Iterable<T>, read: (T) -> List<LocalSubnet>): List<LocalSubnet> =
            interfaces.flatMap {
                try {
                    read(it)
                } catch (_: Exception) {
                    emptyList()
                }
            }
    }
}

internal class NearbyAddresses {
    private data class Service(val hosts: List<InetAddress>, val port: Int)

    private val services = linkedMapOf<String, Service>()

    fun forget(name: String): Boolean = services.remove(name) != null

    fun replace(name: String, hosts: List<InetAddress>, port: Int, networks: List<LocalSubnet>) {
        services.remove(name)
        if (port !in 1..65535 || services.size >= 64) return
        val local = hosts.filter { ip -> networks.none { it.host == ip } && networks.any { it.contains(ip) } }
        if (local.isNotEmpty()) services[name] = Service(local.take(8), port)
    }

    fun addresses(networks: List<LocalSubnet>): List<String> {
        val out = linkedSetOf<String>()
        val entries = services.iterator()
        while (entries.hasNext()) {
            val entry = entries.next()
            val service = entry.value
            val reachable = service.hosts.filter { ip ->
                networks.none { it.host == ip } && networks.any { it.contains(ip) }
            }
            if (reachable.isEmpty()) {
                entries.remove()
                continue
            }
            if (reachable.size != service.hosts.size) entry.setValue(service.copy(hosts = reachable))
            for (ip in reachable) {
                val host = ip.hostAddress ?: continue
                out += if (ip is Inet6Address) "[$host]:${service.port}" else "$host:${service.port}"
            }
        }
        return out.take(128)
    }
}

// SetPeers replaces the full list. On discovery failure submit the manual
// destination alone, and let the caller report any failure of that request.
internal fun setTargets(addresses: List<String>, manual: String, apply: (String) -> Unit): Boolean {
    val automatic = addresses.filter { it != manual }
    if (automatic.isEmpty()) {
        apply(manual)
        return true
    }
    return try {
        apply((automatic + listOfNotNull(manual.takeIf { it.isNotEmpty() })).joinToString("\n"))
        true
    } catch (_: Exception) {
        apply(manual)
        false
    }
}
