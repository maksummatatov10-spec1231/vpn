package com.orbitvpn.client

import android.content.Context
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.net.InetAddress
import java.net.ServerSocket
import java.util.UUID

/** A/B only: standard HEV TUN -> authenticated Xray SOCKS on device loopback. */
internal object SocksTestTunnel:OrbitVpnService.TestTunnel {
    override fun start(context:Context,fd:Int,tunConfig:JSONObject,bootstrapDns:String?,protect:(Int)->Boolean):AutoCloseable {
        val port=ServerSocket(0,1,InetAddress.getByName("127.0.0.1")).use { it.localPort }
        val password=UUID.randomUUID().toString()
        // Preserve tag, sniffing, routing and DNS. Change only the packet adapter.
        val inbound=tunConfig.getJSONArray("inbounds").getJSONObject(0).put("protocol","socks")
            .put("listen","127.0.0.1").put("port",port)
            .put("settings",JSONObject().put("auth","password").put("udp",true).put("ip","127.0.0.1")
                .put("accounts",JSONArray().put(JSONObject().put("user","orbit").put("pass",password))))
        tunConfig.getJSONObject("env").remove("xray.tun.fd")
        check(inbound.getString("tag")=="tun")
        val binding=Class.forName("hev.htproxy.TProxyService")
        val start=binding.getMethod("TProxyStartService",String::class.java,Int::class.javaPrimitiveType!!)
        val stop=binding.getMethod("TProxyStopService")
        val file=File.createTempFile("orbit-test-tun-",".yml",context.cacheDir)
        try {
            file.writeText("""
                tunnel:
                  name: orbit0
                  mtu: 1500
                  ipv4: 172.31.249.1
                  ipv6: 'fd7b:2a64:19e3::1'
                socks5:
                  address: 127.0.0.1
                  port: $port
                  udp: 'udp'
                  username: 'orbit'
                  password: '$password'
                misc:
                  connect-timeout: 8000
                  log-level: error
            """.trimIndent())
            AndroidCore.start(context,tunConfig,bootstrapDns,protect)
            check(start.invoke(null,file.absolutePath,fd)==true) {"Alternate test TUN did not start"}
            // The JNI worker parses YAML asynchronously. Keep this app-private
            // file only until the worker has stopped. The service owns the fd.
            return AutoCloseable { try { stop.invoke(null) } finally { file.delete() } }
        } catch (e:Throwable) {
            file.delete()
            throw e
        }
    }
}
