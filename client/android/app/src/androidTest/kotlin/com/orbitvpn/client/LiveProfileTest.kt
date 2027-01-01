package com.orbitvpn.client

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.ParcelFileDescriptor
import android.os.SystemClock
import android.util.Log
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import okhttp3.ConnectionPool
import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONObject
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.net.Proxy
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit

/** Explicit GitHub Actions run only. Never print input profiles or exceptions. */
@RunWith(AndroidJUnit4::class)
class LiveProfileTest {
    private val context=ApplicationProvider.getApplicationContext<Context>()
    private val instrumentation=InstrumentationRegistry.getInstrumentation()
    private val pingUrl="https://www.gstatic.com/generate_204"
    private val backupUrl="https://cp.cloudflare.com/generate_204"
    private val pageUrl="https://example.com/"

    private fun open(url:String, code:Int, checkPage:Boolean=false):String {
        val pool=ConnectionPool(0,1,TimeUnit.SECONDS)
        val client=OkHttpClient.Builder().proxy(Proxy.NO_PROXY).connectionPool(pool)
            .followRedirects(false).retryOnConnectionFailure(false).callTimeout(8,TimeUnit.SECONDS).build()
        return try {
            client.newCall(Request.Builder().url(url).build()).execute().use { response ->
                if(response.code!=code) "http-${response.code}"
                else if(checkPage && !response.peekBody(4096).string().contains("Example Domain")) "unexpected-body"
                else "ok"
            }
        } catch (_:java.net.UnknownHostException) {"dns"}
        catch (_:javax.net.ssl.SSLException) {"tls"}
        catch (_:java.io.InterruptedIOException) {"timeout"}
        catch (_:Exception) {"no-response"}
        finally { pool.evictAll() }
    }

    private fun probe(config:JSONObject):String {
        val result=CompletableFuture<String>()
        instrumentation.runOnMainSync {
            val request=JSONObject().put("config",config).put("profileRoute",true)
                .put("method","head").put("url",pingUrl).put("attempts",1)
            OrbitProbeService.request(context,request) {answer,_ ->
                val sample=runCatching {JSONObject(answer ?: "{}").optJSONArray("samples")?.optLong(0)}.getOrNull()
                result.complete(if(sample!=null && sample>0) "ok-${sample}ms" else "no-response")
            }
        }
        return runCatching {result.get(35,TimeUnit.SECONDS)}.getOrDefault("timeout")
    }

    private fun activeVpn():Boolean {
        val manager=context.getSystemService(ConnectivityManager::class.java) ?: return false
        val end=SystemClock.elapsedRealtime()+4000
        do {
            val network=manager.activeNetwork
            if(manager.getNetworkCapabilities(network)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN)==true) return true
            SystemClock.sleep(100)
        } while(SystemClock.elapsedRealtime()<end)
        return false
    }

    @Test fun liveRoutedPingAndSiteThroughAndroidVpn() {
        val args=InstrumentationRegistry.getArguments()
        val testTunnel=if(args.getString("orbit_socks_tun")=="1") SocksTestTunnel else null
        val index=args.getString("orbit_profile")?.toIntOrNull()?.takeIf {it in 1..3}
            ?: error("Pass an explicit live profile number")
        val shell=instrumentation.uiAutomation
        ParcelFileDescriptor.AutoCloseInputStream(shell.executeShellCommand("am start -W -n com.orbitvpn.client/.MainActivity"))
            .use {it.readBytes()}
        val controlPing=open(pingUrl,204)
        val controlPage=open(pageUrl,200,true)
        Log.i("OrbitLiveCheck","ORBIT_ANDROID_CONTROL ping=$controlPing page=$controlPage")
        val file=File(context.filesDir,"live-profile-$index.json")
        var importStage="rejected"
        val imported=try {
            when {
                !file.isFile -> {importStage="missing";null}
                file.length() !in 1L..(128L*1024) -> {importStage="size";null}
                else -> AndroidCore.import(context,JSONObject().put("text",file.readText()))
                    .getJSONArray("profiles").takeIf {it.length()==1}?.getJSONObject(0)?.getJSONObject("config")
            }
        } catch (_:org.json.JSONException) {importStage="invalid";null}
        catch (_:Exception) {null}
        finally {file.delete()}
        if(imported==null) {
            Log.i("OrbitLiveCheck","ORBIT_ANDROID_PROFILE $index import=$importStage")
            error("Private input did not import")
        }
        val ping=probe(imported)
        Log.i("OrbitLiveCheck","ORBIT_ANDROID_STAGE $index ping=$ping")
        var page="not-tested"
        var tunnel="startup-failed"
        var tunnelPing="not-tested"
        try {
            val request=JSONObject().put("id","ci-live-$index").put("config",imported).put("routing",true)
            OrbitVpnService.connectForTunTest(context,request,testTunnel).get(15,TimeUnit.SECONDS)
            tunnel="not-active"
            if(activeVpn()) {
                tunnel="active"
                Log.i("OrbitLiveCheck","ORBIT_ANDROID_STAGE $index tun=active")
                tunnelPing=open(pingUrl,204).let { if(it=="ok") it else open(backupUrl,204) }
                page=open(pageUrl,200,true)
            }
        } catch (_:Exception) { /* Report fixed stages only. */ }
        catch (_:LinkageError) { tunnel="adapter-unavailable" }
        Log.i("OrbitLiveCheck","ORBIT_ANDROID_STAGE $index tunPing=$tunnelPing page=$page")
        val stopped=runCatching {OrbitVpnService.disconnect(context).get(12,TimeUnit.SECONDS)}.isSuccess
        Log.i("OrbitLiveCheck","ORBIT_ANDROID_PROFILE $index ping=$ping tun=$tunnel tunPing=$tunnelPing page=$page stopped=$stopped")
        assertTrue("Live Android checks did not pass for this profile",
            ping.startsWith("ok-") && tunnelPing=="ok" && page=="ok" && stopped)
    }
}
