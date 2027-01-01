package com.orbitvpn.client

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import org.json.JSONObject
import java.net.Inet4Address
import java.net.InetAddress
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

/** Live comparison only: change the dial address, never a TLS or REALITY identity. */
internal object EndpointResolutionExperiment {
    fun forActiveNetwork(context:Context, profile:JSONObject):Pair<JSONObject,Int> {
        val manager=context.getSystemService(ConnectivityManager::class.java) ?: return profile to 0
        val network=manager.activeNetwork ?: return profile to 0
        if(manager.getNetworkCapabilities(network)?.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)!=true) return profile to 0
        val resolver=Executors.newFixedThreadPool(2) { task -> Thread(task,"orbit-endpoint-dns").apply {isDaemon=true} }
        return try {
            val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(5)
            rewrite(profile) { host ->
                val remaining=deadline-System.nanoTime()
                if(remaining<=0) emptyList() else {
                    val query=resolver.submit<List<InetAddress>> {network.getAllByName(host).toList()}
                    try {query.get(remaining,TimeUnit.NANOSECONDS)}
                    catch (_:Exception) {query.cancel(true);emptyList()}
                }
            }
        } finally {resolver.shutdownNow()}
    }

    internal fun rewrite(profile:JSONObject,lookup:(String)->List<InetAddress>):Pair<JSONObject,Int> {
        val clone=JSONObject(profile.toString())
        val outbounds=clone.optJSONArray("outbounds") ?: return clone to 0
        val useIpv4=clone.optJSONObject("dns")?.optString("queryStrategy")=="UseIPv4"
        val cache=mutableMapOf<String,List<InetAddress>>()
        var count=0
        for(i in 0 until outbounds.length()) {
            val node=outbounds.optJSONObject(i) ?: continue
            if(node.optString("protocol")!="vless") continue
            val stream=node.optJSONObject("streamSettings") ?: continue
            if(stream.optString("security")!="reality" || stream.optString("network") !in listOf("tcp","raw")) continue
            if(stream.optJSONObject("realitySettings")?.optString("serverName").isNullOrBlank()) continue
            // An explicit authenticated server identity is required. Keep HTTP,
            // WebSocket and gRPC authorities and all literal addresses untouched.
            val header=stream.optJSONObject("rawSettings")?.optJSONObject("header")
                ?: stream.optJSONObject("tcpSettings")?.optJSONObject("header")
            if(header!=null && header.optString("type","none")!="none") continue
            val peers=node.optJSONObject("settings")?.optJSONArray("vnext") ?: continue
            for(j in 0 until peers.length()) {
                val peer=peers.optJSONObject(j) ?: continue
                val host=peer.optString("address")
                if(host.length !in 1..253 || !host.matches(Regex("[a-zA-Z0-9.-]+")) || host.none {it.isLetter()}) continue
                if(cache.size>=8 && host !in cache) continue
                val addresses=cache.getOrPut(host) { lookup(host).filterNot {
                    it.isAnyLocalAddress || it.isLoopbackAddress || it.isLinkLocalAddress || it.isMulticastAddress
                } }
                val selected=if(useIpv4) addresses.firstOrNull {it is Inet4Address} else addresses.firstOrNull()
                val address=selected?.hostAddress ?: continue
                peer.put("address",address)
                count++
            }
        }
        return clone to count
    }
}
