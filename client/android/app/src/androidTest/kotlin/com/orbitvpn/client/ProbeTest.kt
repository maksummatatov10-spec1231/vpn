package com.orbitvpn.client

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.VpnService
import android.os.SystemClock
import android.util.Log
import android.os.ParcelFileDescriptor
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.tls.HandshakeCertificates
import okhttp3.tls.HeldCertificate
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import java.io.DataInputStream
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

@RunWith(AndroidJUnit4::class)
class ProbeTest {
    private val context = ApplicationProvider.getApplicationContext<Context>()
    private val loopback=InetAddress.getByName("127.0.0.1")

    @Test fun installedApkUsesRealXrayForHttpsMethods() {
        val cert=HeldCertificate.Builder().addSubjectAlternativeName("127.0.0.1").build()
        val serverTls=HandshakeCertificates.Builder().heldCertificate(cert).build()
        val clientTls=HandshakeCertificates.Builder().addTrustedCertificate(cert.certificate).build()
        val client=OkHttpClient.Builder().sslSocketFactory(clientTls.sslSocketFactory(),clientTls.trustManager).build()
        MockWebServer().use { endpoint ->
            endpoint.useHttps(serverTls.sslSocketFactory(),false)
            endpoint.start(loopback,0)
            ServerSocket(0,10,loopback).use { relay ->
                val workers=Executors.newCachedThreadPool()
                workers.execute {
                    while(!relay.isClosed) {
                        val upstream=runCatching { relay.accept() }.getOrNull() ?: break
                        workers.execute { runCatching { upstream.use { serve(it,endpoint.port,workers) } } }
                    }
                }
                try {
                    val profile=JSONObject().put("outbounds",JSONArray().put(JSONObject().put("protocol","socks")
                        .put("settings",JSONObject().put("address","127.0.0.1").put("port",relay.localPort))))
                    val request=JSONObject().put("config",profile).put("url","https://127.0.0.1:${endpoint.port}/probe").put("attempts",1)
                    for(method in listOf("head","get")) {
                        endpoint.enqueue(MockResponse().setResponseCode(204))
                        val report=AndroidCore.proxyProbe(context,request.put("method",method),client)
                        assertEquals(report.toString(),method,report.getString("method"))
                        assertTrue(report.toString(),report.getJSONArray("samples").optLong(0)>0)
                        assertEquals(method.uppercase(),endpoint.takeRequest(4,TimeUnit.SECONDS)?.method)
                    }
                    endpoint.enqueue(MockResponse().setResponseCode(403))
                    val report=AndroidCore.proxyProbe(context,request,client)
                    assertTrue(report.toString(),report.getJSONArray("samples").isNull(0))
                    assertTrue(report.toString(),report.getString("reason").contains("403"))
                    assertEquals("GET",endpoint.takeRequest(4,TimeUnit.SECONDS)?.method)
                    // The first node intentionally cannot relay this request. A
                    // profile probe must apply the imported rule and use backup.
                    val backup=profile.getJSONArray("outbounds").getJSONObject(0).put("tag","backup")
                    val dead=JSONObject().put("protocol","socks").put("tag","main")
                        .put("settings",JSONObject().put("address","127.0.0.1").put("port",1))
                    val balanced=JSONObject().put("outbounds",JSONArray().put(dead).put(backup))
                        .put("inbounds",JSONArray().put(JSONObject().put("protocol","socks").put("tag","original")))
                        .put("routing",JSONObject().put("balancers",JSONArray().put(JSONObject().put("tag","pool")
                            .put("selector",JSONArray().put("backup")))).put("rules",JSONArray().put(JSONObject().put("type","field")
                            .put("inboundTag",JSONArray().put("original")).put("balancerTag","pool"))))
                    val routed=request.put("config",balanced).put("profileRoute",true).put("method","head")
                    endpoint.enqueue(MockResponse().setResponseCode(204))
                    val whole=AndroidCore.proxyProbe(context,JSONObject(OrbitProbeService.binderPayload(routed)),client)
                    assertEquals("profile",whole.getString("scope"))
                    assertTrue(whole.toString(),whole.getJSONArray("samples").optLong(0)>0)
                    assertEquals("HEAD",endpoint.takeRequest(4,TimeUnit.SECONDS)?.method)
                    val first=AndroidCore.proxyProbe(context,JSONObject(OrbitProbeService.binderPayload(routed.put("profileRoute",false))),client)
                    assertTrue(first.toString(),first.getJSONArray("samples").isNull(0))
                } finally { relay.close();workers.shutdownNow() }
            }
        }
    }

    @Test fun balancedJsonKeepsRoutingWithoutImportedListeners() {
        val fixture=InstrumentationRegistry.getInstrumentation().context.assets.open("balanced_profile.json")
            .bufferedReader().use {it.readText()}
        val imported=AndroidCore.import(context,JSONObject().put("text",fixture)).getJSONArray("profiles")
        assertEquals(1,imported.length())
        val saved=JSONObject(imported.getJSONObject(0).getJSONObject("config").toString())
        assertFalse(saved.has("inbounds"))
        val prepared=AndroidCore.prepareConfig(saved,true,7,"unused")
        assertFalse(prepared.has("orbitInboundTags"))
        assertEquals(1,prepared.getJSONArray("inbounds").length())
        assertEquals(3,prepared.getJSONArray("outbounds").length())
        assertTrue(prepared.has("burstObservatory"))
        val routing=prepared.getJSONObject("routing")
        assertEquals(1,routing.getJSONArray("balancers").length())
        val rules=routing.getJSONArray("rules")
        assertEquals("[\"tun\"]",rules.getJSONObject(0).getJSONArray("inboundTag").toString())
        assertEquals("[\"dns-internal\",\"dns-upstream\"]",rules.getJSONObject(1).getJSONArray("inboundTag").toString())
    }

    @Test fun lteStyleLoopbackFailoverSurvivesImportAndRejectsCycles() {
        val fixture=InstrumentationRegistry.getInstrumentation().context.assets.open("loopback_failover.json")
            .bufferedReader().use {it.readText()}
        fun importText(text:String) = AndroidCore.import(context,JSONObject().put("text",text)).getJSONArray("profiles")
        val profiles=importText(fixture)
        assertEquals(1,profiles.length())
        val saved=profiles.getJSONObject(0).getJSONObject("config")
        val prepared=AndroidCore.prepareConfig(saved,true,7,"unused")
        val rules=prepared.getJSONObject("routing").getJSONArray("rules")
        assertEquals("backup-internal",rules.getJSONObject(0).getJSONArray("inboundTag").getString(0))
        assertEquals("tun",rules.getJSONObject(1).getJSONArray("inboundTag").getString(0))
        assertEquals("loopback",prepared.getJSONArray("outbounds").getJSONObject(2).getString("protocol"))
        assertEquals(1,AndroidCore.prepareConfig(saved,false,7,"unused").getJSONArray("outbounds").length())
        val cycle=fixture.replace("\"fallbackTag\":\"backup-node\"","\"fallbackTag\":\"fallback-dispatch\"")
        assertTrue(cycle!=fixture)
        assertTrue(runCatching {importText(cycle)}.isFailure)
    }

    @Test fun vpnAdvertisesOnlyUnconditionalLiteralProfileResolvers() {
        val profile=JSONObject("""{"dns":{"servers":[
          {"address":"192.0.2.1","domains":["example.test"]},
          {"address":"192.0.2.2","skipFallback":true},
          {"address":"192.0.2.3","port":5353},
          "https://resolver.example.test/dns-query", "127.0.0.1", "0.0.0.0", "fe80::1",
          "192.0.2.53", "192.0.2.53", {"address":"192.0.2.54"}
        ]}}""")
        assertEquals(listOf("192.0.2.53","192.0.2.54"),AndroidCore.tunnelDns(profile,true).map {it.hostAddress})
        assertEquals(AndroidCore.tunnelDns(JSONObject(),true),AndroidCore.tunnelDns(profile,false))
    }

    @Test fun endpointExperimentKeepsAuthenticationAndRoutingIntact() {
        val original=JSONObject("""{
            "dns":{"queryStrategy":"UseIPv4"},
            "routing":{"rules":[{"type":"field","network":"tcp","outboundTag":"relay"}]},
            "outbounds":[
              {"tag":"relay","protocol":"vless","settings":{"vnext":[{"address":"endpoint.example.test","port":443}]},
                "streamSettings":{"network":"tcp","security":"reality","realitySettings":{"serverName":"identity.example.test","fingerprint":"safari"}}},
              {"protocol":"vless","settings":{"vnext":[{"address":"ws.example.test","port":443}]},
                "streamSettings":{"network":"ws","security":"tls","tlsSettings":{"serverName":"ws.example.test"}}},
              {"protocol":"vless","settings":{"vnext":[{"address":"no-name.example.test","port":443}]},
                "streamSettings":{"network":"tcp","security":"reality","realitySettings":{}}}
            ]
        }""")
        val untouched=original.toString()
        val (resolved,count)=EndpointResolutionExperiment.rewrite(original) { host ->
            assertEquals("endpoint.example.test",host)
            listOf(InetAddress.getByName("2001:db8::95"),InetAddress.getByName("192.0.2.95"))
        }
        assertEquals(1,count)
        assertEquals(untouched,original.toString())
        val outbound=resolved.getJSONArray("outbounds")
        val peer=outbound.getJSONObject(0).getJSONObject("settings").getJSONArray("vnext").getJSONObject(0)
        assertEquals("192.0.2.95",peer.getString("address"))
        peer.put("address","endpoint.example.test")
        assertEquals(untouched,resolved.toString())
    }

    @Test fun androidVpnTunForwardsDnsAndAnAppRequestWithImportedDestinationSniffing() {
        val shell=InstrumentationRegistry.getInstrumentation().uiAutomation
        fun command(cmd:String)=ParcelFileDescriptor.AutoCloseInputStream(shell.executeShellCommand(cmd))
            .bufferedReader().use {it.readText()}
        command("am start -W -n com.orbitvpn.client/.MainActivity")
        assertNull("Test emulator must approve Orbit VPN before instrumentation",VpnService.prepare(context))
        ServerSocket(0,5,loopback).use { relay ->
            relay.soTimeout=9000
            val executor=Executors.newSingleThreadExecutor()
            val host="orbit-tun.example.test"
            val dnsAddress="192.0.2.53"
            val destination="198.51.100.80"
            val received=executor.submit<String> {
                relay.accept().use { socket ->
                    socket.soTimeout=5000
                    val input=DataInputStream(socket.getInputStream())
                    val out=socket.getOutputStream()
                    check(input.readUnsignedByte()==5)
                    input.readFully(ByteArray(input.readUnsignedByte()))
                    out.write(byteArrayOf(5,0));out.flush()
                    check(input.readUnsignedByte()==5 && input.readUnsignedByte()==1 && input.readUnsignedByte()==0)
                    check(input.readUnsignedByte()==3) {"VPN forwarded the original IP instead of the sniffed hostname"}
                    val observed=ByteArray(input.readUnsignedByte()).also {input.readFully(it)}.decodeToString()
                    check(observed==host && input.readUnsignedShort()==80)
                    out.write(byteArrayOf(5,0,0,1,127,0,0,1,0,0));out.flush()
                    val request=input.bufferedReader()
                    check(request.readLine()=="GET /probe HTTP/1.1")
                    while(!request.readLine().isNullOrEmpty()) { /* finish request headers */ }
                    val proof="orbit-tun-ok"
                    out.write("HTTP/1.1 200 OK\r\nContent-Length: ${proof.length}\r\nConnection: close\r\n\r\n$proof".toByteArray())
                    out.flush()
                    observed
                }
            }
            try {
                val raw="""{
                  "inbounds":[{"protocol":"socks","tag":"old","port":9999,"sniffing":{"enabled":true,"routeOnly":false,"destOverride":["http"]}}],
                  "dns":{"hosts":{"$host":"$destination"},"servers":["$dnsAddress"],"queryStrategy":"UseIPv4"},
                  "outbounds":[{"protocol":"socks","tag":"relay","settings":{"address":"127.0.0.1","port":${relay.localPort}}},
                    {"protocol":"blackhole","tag":"deny"},{"protocol":"dns","tag":"fixture-dns"}],
                  "routing":{"rules":[
                    {"inboundTag":["old"],"network":"tcp,udp","port":"53","ip":["$dnsAddress/32"],"outboundTag":"fixture-dns","type":"field"},
                    {"domain":["full:$host"],"outboundTag":"relay","type":"field"},
                    {"ip":["$destination/32"],"outboundTag":"relay","type":"field"},
                    {"network":"tcp,udp","outboundTag":"deny","type":"field"}
                  ]}
                }"""
                val stored=AndroidCore.import(context,JSONObject().put("text",raw)).getJSONArray("profiles")
                    .getJSONObject(0).getJSONObject("config")
                val config=JSONObject(stored.toString())
                assertFalse(config.has("inbounds"))
                val runtime=AndroidCore.prepareConfig(config,true,7,"unused")
                assertFalse(runtime.getJSONArray("inbounds").getJSONObject(0).getJSONObject("sniffing").getBoolean("routeOnly"))
                assertFalse(runtime.has("orbitDestinationSniffProtocols"))
                assertEquals("http",runtime.getJSONArray("inbounds").getJSONObject(0).getJSONObject("sniffing").getJSONArray("destOverride").getString(0))
                val adapter=if(InstrumentationRegistry.getArguments().getString("orbit_socks_tun")=="1") SocksTestTunnel else null
                OrbitVpnService.connectForTunTest(context,JSONObject().put("id","test-tun").put("config",config),adapter).get(15,TimeUnit.SECONDS)
                // The debug seam includes the instrumentation UID in the VPN.
                // TEST-NET avoids touching any remote endpoint. The reply must
                // come back through the imported UDP DNS rule before TCP starts.
                val resolver=AndroidCore.tunnelDns(config,true).single()
                val lookup=runCatching {lookupThroughTun(awaitVpnNetwork(resolver),host,resolver)}
                val resolved=lookup.getOrNull()
                val dnsOk=resolved?.hostAddress==destination
                Log.i("OrbitTunFixture",if(dnsOk) "dns=ok" else "dns=failed")
                // Even if DNS didn't work, verify the separate TCP path with
                // the same synthetic TEST-NET address. Never fall back outside VPN.
                val testAddress=if(dnsOk && resolved!=null) resolved else InetAddress.getByName(destination)
                val result=Socket().use { probe ->
                    probe.soTimeout=6000
                    probe.connect(InetSocketAddress(testAddress,80),5000)
                    probe.getOutputStream().apply {
                        write("GET /probe HTTP/1.1\r\nHost: $host\r\nConnection: close\r\n\r\n".toByteArray())
                        flush()
                    }
                    // Xray may keep the TUN flow open after the reply. Don't
                    // make the assertion depend on an EOF from its TCP stack.
                    val r=probe.getInputStream().bufferedReader()
                    check(r.readLine()=="HTTP/1.1 200 OK")
                    while(!r.readLine().isNullOrEmpty()) { /* finish response headers */ }
                    CharArray(12).let { body ->
                        var offset=0
                        while(offset<body.size) {
                            val count=r.read(body,offset,body.size-offset)
                            check(count>0)
                            offset+=count
                        }
                        body.concatToString()
                    }
                }
                assertEquals(host, received.get(10,TimeUnit.SECONDS))
                assertTrue("Expected the local SOCKS relay response through Android TUN",result.contains("orbit-tun-ok"))
                Log.i("OrbitTunFixture","tcp=ok")
                lookup.getOrThrow()
                assertTrue("Expected the local DNS response through Android TUN",dnsOk)
            } finally {
                runCatching { OrbitVpnService.disconnect(context).get(10,TimeUnit.SECONDS) }
                relay.close();executor.shutdownNow()
            }
        }
    }

    @Test fun privateProcessReturnsValidationErrorOverBinder() {
        val done=CountDownLatch(1)
        var error:String?=null
        InstrumentationRegistry.getInstrumentation().runOnMainSync {
            OrbitProbeService.request(context,JSONObject("""{"method":"head","url":"http://127.0.0.1"}""")) { _, why -> error=why;done.countDown() }
        }
        assertTrue(done.await(12,TimeUnit.SECONDS))
        assertTrue(error,error?.startsWith("Нужен HTTPS URL")==true)
    }

    private fun awaitVpnNetwork(resolver:InetAddress):Network {
        val manager=context.getSystemService(ConnectivityManager::class.java) ?: error("No connectivity manager")
        val deadline=SystemClock.elapsedRealtime()+5000
        while(SystemClock.elapsedRealtime()<deadline) {
            val network=manager.activeNetwork
            if(network!=null && manager.getNetworkCapabilities(network)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN)==true &&
                manager.getLinkProperties(network)?.dnsServers?.contains(resolver)==true) return network
            SystemClock.sleep(100)
        }
        error("Android did not publish the VPN network with the expected DNS resolver")
    }

    private fun lookupThroughTun(network:Network, host:String, resolver:InetAddress):InetAddress {
        val header=byteArrayOf(0x4f,0x52,1,0,0,1,0,0,0,0,0,0)
        val qname=host.split('.').flatMap { label -> listOf(label.length.toByte())+label.toByteArray().toList() }.toByteArray()
        val query=header+qname+byteArrayOf(0,0,1,0,1) // A, IN
        return DatagramSocket().use { socket ->
            socket.soTimeout=5000
            network.bindSocket(socket)
            socket.connect(resolver,53)
            socket.send(DatagramPacket(query,query.size,resolver,53))
            val packet=DatagramPacket(ByteArray(512),512)
            socket.receive(packet)
            assertTrue(packet.length>=query.size+16)
            val response=packet.data.copyOf(packet.length)
            assertArrayEquals(header.copyOf(2),response.copyOf(2))
            assertEquals(0x80,response[2].toInt() and 0x80)
            assertEquals(1,response[7].toInt())
            InetAddress.getByAddress(response.takeLast(4).toByteArray())
        }
    }

    // Synthetic SOCKS fixture exclusively forwards to the local test origin.
    private fun serve(connection:Socket, port:Int, workers:java.util.concurrent.ExecutorService) {
        connection.soTimeout=5000
        val source=DataInputStream(connection.getInputStream())
        val sink=connection.getOutputStream()
        check(source.readUnsignedByte()==5)
        source.readFully(ByteArray(source.readUnsignedByte()))
        sink.write(byteArrayOf(5,0));sink.flush()
        check(source.readUnsignedByte()==5 && source.readUnsignedByte()==1 && source.readUnsignedByte()==0)
        check(source.readUnsignedByte()==1)
        val ip=ByteArray(4).also {source.readFully(it)}
        check(ip.contentEquals(loopback.address) && source.readUnsignedShort()==port)
        Socket(loopback,port).use { origin ->
            origin.soTimeout=5000
            sink.write(byteArrayOf(5,0,0,1,127,0,0,1,0,0));sink.flush()
            val reverse=workers.submit {runCatching { origin.getInputStream().copyTo(sink);connection.shutdownOutput() }}
            runCatching { source.copyTo(origin.getOutputStream());origin.shutdownOutput() }
            runCatching { reverse.get(5,TimeUnit.SECONDS) }
        }
    }
}
