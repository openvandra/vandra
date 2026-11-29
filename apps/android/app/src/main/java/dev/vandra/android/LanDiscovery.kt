package dev.vandra.android

import android.content.Context
import android.net.ConnectivityManager
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Build
import android.os.Handler
import android.os.Looper
import java.net.Inet4Address
import java.nio.ByteBuffer

// LanDiscovery looks for Nodes advertising on the local network until it
// is stopped, telling onChange each list it has, on the main thread.
class LanDiscovery(context: Context, private val onChange: (Collection<FoundNode>) -> Unit) {
    private val nsd = context.getSystemService(NsdManager::class.java)
    private val connectivity = context.getSystemService(ConnectivityManager::class.java)
    private val main = Handler(Looper.getMainLooper())
    private val found = LinkedHashMap<String, FoundNode>()
    private val watching = HashMap<String, NsdManager.ServiceInfoCallback>()
    // Before Android 14 a resolve runs one at a time.
    private val toResolve = ArrayDeque<NsdServiceInfo>()
    private var resolving = false
    private var stopped = false

    private val listener = object : NsdManager.DiscoveryListener {
        override fun onDiscoveryStarted(serviceType: String) {}
        override fun onDiscoveryStopped(serviceType: String) {}
        override fun onStartDiscoveryFailed(serviceType: String, errorCode: Int) {}
        override fun onStopDiscoveryFailed(serviceType: String, errorCode: Int) {}
        override fun onServiceFound(info: NsdServiceInfo) = main.post { seen(info) }.let {}
        override fun onServiceLost(info: NsdServiceInfo) = main.post { lost(info.serviceName) }.let {}
    }

    fun start() {
        nsd.discoverServices(SERVICE, NsdManager.PROTOCOL_DNS_SD, listener)
    }

    fun stop() {
        if (stopped) return
        stopped = true
        runCatching { nsd.stopServiceDiscovery(listener) }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            for (callback in watching.values) runCatching { nsd.unregisterServiceInfoCallback(callback) }
        }
        watching.clear()
        toResolve.clear()
    }

    private fun seen(info: NsdServiceInfo) {
        if (stopped || info.serviceName in watching || found.size >= MAX_FOUND) return
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) watch(info) else queue(info)
    }

    private fun watch(info: NsdServiceInfo) {
        val name = info.serviceName
        val callback = object : NsdManager.ServiceInfoCallback {
            override fun onServiceInfoCallbackRegistrationFailed(errorCode: Int) {}
            override fun onServiceUpdated(info: NsdServiceInfo) = main.post { resolved(name, info) }.let {}
            override fun onServiceLost() = main.post { lost(name) }.let {}
            override fun onServiceInfoCallbackUnregistered() {}
        }
        watching[name] = callback
        nsd.registerServiceInfoCallback(info, main::post, callback)
    }

    private fun queue(info: NsdServiceInfo) {
        if (toResolve.none { it.serviceName == info.serviceName }) toResolve.addLast(info)
        next()
    }

    @Suppress("DEPRECATION")
    private fun next() {
        if (resolving || stopped) return
        val info = toResolve.removeFirstOrNull() ?: return
        resolving = true
        nsd.resolveService(info, object : NsdManager.ResolveListener {
            override fun onResolveFailed(info: NsdServiceInfo, errorCode: Int) = main.post { resolvedOne() }.let {}
            override fun onServiceResolved(info: NsdServiceInfo) = main.post {
                resolved(info.serviceName, info)
                resolvedOne()
            }.let {}
        })
    }

    private fun resolvedOne() {
        resolving = false
        next()
    }

    @Suppress("DEPRECATION")
    private fun resolved(name: String, info: NsdServiceInfo) {
        if (stopped) return
        val hosts = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) info.hostAddresses else listOfNotNull(info.host)
        val resolved = hosts.filterIsInstance<Inet4Address>().map { ByteBuffer.wrap(it.address).int }
        val node = FoundNode.from(info.attributes, info.port, resolved, local()) ?: return
        if (found[name] == node) return
        found[name] = node
        onChange(found.values.toList())
    }

    private fun lost(name: String) {
        if (stopped) return
        watching.remove(name)?.let { callback ->
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                runCatching { nsd.unregisterServiceInfoCallback(callback) }
            }
        }
        if (found.remove(name) == null) return
        onChange(found.values.toList())
    }

    private fun local(): List<FoundNode.Local> {
        val link = connectivity.getLinkProperties(connectivity.activeNetwork) ?: return emptyList()
        return link.linkAddresses
            .filter { it.address is Inet4Address }
            .map { FoundNode.Local(ByteBuffer.wrap(it.address.address).int, it.prefixLength) }
    }

    companion object {
        private const val SERVICE = "_vandra._tcp"
        private const val MAX_FOUND = 32
    }
}
