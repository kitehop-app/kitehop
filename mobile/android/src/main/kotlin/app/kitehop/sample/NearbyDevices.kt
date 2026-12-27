package app.kitehop.sample

import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Build
import java.util.UUID
import java.util.concurrent.Executor
import java.util.concurrent.RejectedExecutionException

// NSD provides connection candidates only. No discovery record authorizes a
// connection, and addresses are never used to merge device identities.
internal class NearbyDevices(
    private val nsd: NsdManager,
    private val connectivity: ConnectivityManager,
    private val executor: Executor,
    private val update: (List<String>, Boolean) -> Unit,
) {
    private val instance = "KiteHop-" + UUID.randomUUID()
    private var registered = instance
    private var closed = false
    private var degraded = false
    private val pending = linkedMapOf<String, NsdServiceInfo>()
    private val resolved = NearbyAddresses()
    private var resolving: NsdServiceInfo? = null
    private var lost = false

    private fun post(block: () -> Unit) {
        try {
            executor.execute { if (!closed) block() }
        } catch (_: RejectedExecutionException) {
            // The activity has finished and its worker is already gone.
        }
    }

    private fun publish(networks: List<LocalSubnet> = LocalSubnet.current()) {
        update(resolved.addresses(networks), degraded)
    }

    private val networkChanges = object : ConnectivityManager.NetworkCallback() {
        override fun onLost(network: Network) = post { publish() }
        override fun onLinkPropertiesChanged(network: Network, linkProperties: LinkProperties) = post { publish() }
    }

    private fun unavailable() {
        degraded = true
        publish()
    }

    private val registration = object : NsdManager.RegistrationListener {
        override fun onServiceRegistered(info: NsdServiceInfo) = post {
            registered = info.serviceName
            forget(registered)
        }

        override fun onRegistrationFailed(info: NsdServiceInfo, errorCode: Int) = post { unavailable() }
        override fun onServiceUnregistered(info: NsdServiceInfo) = Unit
        override fun onUnregistrationFailed(info: NsdServiceInfo, errorCode: Int) = Unit
    }

    private val discovery = object : NsdManager.DiscoveryListener {
        override fun onDiscoveryStarted(type: String) = Unit
        override fun onDiscoveryStopped(type: String) = Unit
        override fun onStartDiscoveryFailed(type: String, errorCode: Int) = post { unavailable() }
        override fun onStopDiscoveryFailed(type: String, errorCode: Int) = Unit
        override fun onServiceLost(info: NsdServiceInfo) = post { forget(info.serviceName) }
        override fun onServiceFound(info: NsdServiceInfo) = post {
            val name = info.serviceName
            if (name == instance || name == registered || pending.size >= 64) return@post
            if (info.serviceType.trim('.').lowercase() != TYPE) return@post
            pending[name] = info
            resolveNext()
        }
    }

    fun start(port: Int) {
        try {
            // A local Wi-Fi or Ethernet link can change while mobile data
            // remains the default route. Recheck peers on all such links.
            val links = NetworkRequest.Builder()
                .removeCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                .build()
            connectivity.registerNetworkCallback(links, networkChanges)
        } catch (_: RuntimeException) {
            unavailable()
            return
        }
        val service = NsdServiceInfo().apply {
            serviceName = instance
            serviceType = TYPE
            this.port = port
            setAttribute("v", "1.0")
        }
        try {
            nsd.registerService(service, NsdManager.PROTOCOL_DNS_SD, registration)
        } catch (_: RuntimeException) {
            unavailable()
        }
        try {
            nsd.discoverServices(TYPE, NsdManager.PROTOCOL_DNS_SD, discovery)
        } catch (_: RuntimeException) {
            unavailable()
        }
    }

    private fun forget(name: String) {
        pending.remove(name)
        if (resolving?.serviceName == name) lost = true
        if (resolved.forget(name)) publish()
    }

    // Older Android versions accept only one resolve operation at once.
    @Suppress("DEPRECATION")
    private fun resolveNext() {
        if (resolving != null) return
        val item = pending.values.firstOrNull() ?: return
        val name = item.serviceName
        pending.remove(name)
        resolving = item
        lost = false
        val listener = object : NsdManager.ResolveListener {
            override fun onResolveFailed(info: NsdServiceInfo, errorCode: Int) = post { finish(null) }
            override fun onServiceResolved(info: NsdServiceInfo) = post { finish(info) }

            private fun finish(info: NsdServiceInfo?) {
                if (resolving !== item) return
                resolving = null
                if (!lost && info != null && name != registered && name !in pending) {
                    val networks = LocalSubnet.current()
                    val version = info.attributes["v"]?.toString(Charsets.US_ASCII)
                    if (version?.startsWith("1.") == true && info.port in 1..65535) {
                        val hosts = if (Build.VERSION.SDK_INT >= 34) info.hostAddresses else listOfNotNull(info.host)
                        resolved.replace(name, hosts, info.port, networks)
                    } else {
                        resolved.forget(name)
                    }
                    publish(networks)
                }
                resolveNext()
            }
        }
        try {
            nsd.resolveService(item, listener)
        } catch (_: RuntimeException) {
            resolving = null
            pending.clear()
            unavailable()
        }
    }

    fun close() {
        if (closed) return
        closed = true
        runCatching { connectivity.unregisterNetworkCallback(networkChanges) }
        runCatching { nsd.stopServiceDiscovery(discovery) }
        runCatching { nsd.unregisterService(registration) }
    }

    private companion object {
        const val TYPE = "_kitehop._tcp"
    }
}
