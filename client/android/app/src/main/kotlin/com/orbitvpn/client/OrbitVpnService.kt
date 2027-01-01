package com.orbitvpn.client

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.content.pm.ApplicationInfo
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import org.json.JSONObject
import java.util.concurrent.CompletableFuture
import java.util.concurrent.atomic.AtomicReference

class OrbitVpnService : VpnService() {
    private var device:ParcelFileDescriptor?=null
    private var testTunnel:AutoCloseable?=null
    internal fun interface TestTunnel {
        fun start(context:Context, fd:Int, tunConfig:JSONObject, bootstrapDns:String?, protect:(Int)->Boolean):AutoCloseable
    }
    data class State(val active:String="",val since:Long=0,val message:String="",val label:String="") {
        fun json()=JSONObject().put("installed",true).put("active",active).put("mode",if(active.isEmpty())"" else "tun")
            .put("systemProxy",false).put("since",since).put("message",message)
    }
    private data class Start(val config:JSONObject,val promise:CompletableFuture<JSONObject>,val captureTestApp:Boolean,val testTunnel:TestTunnel?)
    companion object {
        private const val START="com.orbitvpn.client.START_VPN"
        private const val STOP="com.orbitvpn.client.STOP_VPN"
        private const val CHANNEL="orbit-tunnel"
        @Volatile internal var snapshot=State();private set
        private val pending=AtomicReference<Start?>()
        private val stopping=AtomicReference<CompletableFuture<JSONObject>?>()
        val changing: Boolean get() = pending.get() != null || stopping.get() != null
        fun connect(c:Context,cfg:JSONObject):CompletableFuture<JSONObject> = connectInternal(c,cfg,false,null)

        // Not exposed through Intents or the Flutter bridge. On an emulator the
        // instrumentation socket uses our UID; include it only in a debug build.
        internal fun connectForTunTest(c:Context,cfg:JSONObject,testTunnel:TestTunnel?=null):CompletableFuture<JSONObject> {
            require((c.applicationInfo.flags and ApplicationInfo.FLAG_DEBUGGABLE)!=0)
            return connectInternal(c,cfg,true,testTunnel)
        }

        private fun connectInternal(c:Context,cfg:JSONObject,captureTestApp:Boolean,testTunnel:TestTunnel?):CompletableFuture<JSONObject> {
            val promise=CompletableFuture<JSONObject>()
            val req=Start(cfg,promise,captureTestApp,testTunnel)
            if(prepare(c)!=null || snapshot.active.isNotEmpty() || !pending.compareAndSet(null,req)) {
                promise.completeExceptionally(IllegalStateException("Нет разрешения VPN или подключение уже идёт"));return promise
            }
            try { c.startForegroundService(Intent(c,OrbitVpnService::class.java).setAction(START)) }
            catch(t:Exception) {pending.compareAndSet(req,null);promise.completeExceptionally(t)}
            OrbitTileService.refresh(c)
            return promise
        }
        fun disconnect(c:Context):CompletableFuture<JSONObject> {
            val result=CompletableFuture<JSONObject>()
            if(snapshot.active.isEmpty()&&pending.get()==null){result.complete(snapshot.json());return result}
            if(!stopping.compareAndSet(null,result)){result.completeExceptionally(IllegalStateException("Отключение уже идёт"));return result}
            try {c.startService(Intent(c,OrbitVpnService::class.java).setAction(STOP))}catch(t:Exception){stopping.compareAndSet(result,null);result.completeExceptionally(t)}
            OrbitTileService.refresh(c)
            return result
        }
    }
    override fun onStartCommand(intent:Intent?,flags:Int,startId:Int):Int {
        when(intent?.action) {
            START -> {
                val request=pending.get()
                if(request==null){stopSelf(startId);return Service.START_NOT_STICKY}
                try { foreground(false) } catch(t:Exception){pending.compareAndSet(request,null);request.promise.completeExceptionally(t);OrbitTileService.refresh(this);stopSelf(startId);return Service.START_NOT_STICKY}
                AndroidCore.vpnJobs.execute {
                    try {
                        if(device!=null)error("Сначала отключите текущее соединение")
                        val id=request.config.optString("id");require(id.isNotEmpty()){"Выберите сервер"}
                        val assets=AndroidCore.assets(this)
                        val bootstrapDns=AndroidCore.bootstrapDns(this)
                        val profile=request.config.getJSONObject("config")
                        val routing=request.config.optBoolean("routing",true)
                        val tunnel=Builder().setSession("Orbit VPN").setMtu(1500)
                            .addAddress("172.31.249.1",30).addAddress("fd7b:2a64:19e3::1",126)
                            .addRoute("0.0.0.0",0).addRoute("::",0)
                            .apply { AndroidCore.tunnelDns(profile,routing).forEach { addDnsServer(it) } }
                            .apply { if(!request.captureTestApp) addDisallowedApplication(packageName) }
                            .setBlocking(false).establish()?:error("Android не разрешил создать VPN")
                        device=tunnel
                        val config=AndroidCore.prepareConfig(profile,routing,tunnel.fd,assets.absolutePath)
                        val adapter=request.testTunnel
                        if(adapter==null) AndroidCore.start(this,config,bootstrapDns,::protect)
                        else testTunnel=adapter.start(this,tunnel.fd,config,bootstrapDns,::protect)
                        snapshot=State(id,System.currentTimeMillis(),label=request.config.optString("name").filterNot(Char::isISOControl).trim().take(36))
                        getSystemService(NotificationManager::class.java).notify(42,notification(true))
                        request.promise.complete(JSONObject().put("status",snapshot.json()))
                    } catch(t:Exception){
                        shutdown("Не удалось запустить VPN")
                        request.promise.completeExceptionally(t)
                        stopSelf(startId)
                    } finally {pending.compareAndSet(request,null);OrbitTileService.refresh(this)}
                }
            }
            STOP -> AndroidCore.vpnJobs.execute {
                shutdown();stopping.getAndSet(null)?.complete(snapshot.json());OrbitTileService.refresh(this);stopSelf(startId)
            }
            else -> stopSelf(startId)
        }
        return Service.START_NOT_STICKY
    }
    private fun notification(up:Boolean):Notification {
        val manager=getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(NotificationChannel(CHANNEL,"Подключение VPN",NotificationManager.IMPORTANCE_LOW))
        val show=PendingIntent.getActivity(this,1,Intent(this,MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP),PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        val stop=PendingIntent.getService(this,2,Intent(this,OrbitVpnService::class.java).setAction(STOP),PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        return Notification.Builder(this,CHANNEL).setSmallIcon(R.drawable.orbit_icon).setContentTitle("Orbit VPN")
            .setContentText(if(up)"Туннель активен" else "Подключение…").setOngoing(true).setVisibility(Notification.VISIBILITY_PRIVATE)
            .setContentIntent(show).addAction(Notification.Action.Builder(null,"Отключить",stop).build()).build()
    }
    private fun foreground(up:Boolean) {
        if(Build.VERSION.SDK_INT>=34)startForeground(42,notification(up),ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        else startForeground(42,notification(up))
    }
    private fun shutdown(message:String="") {
        if(device!=null){
            runCatching { testTunnel?.close() };testTunnel=null
            AndroidCore.stop();runCatching{device?.close()};device=null
        }
        snapshot=State(message=message)
        stopForeground(STOP_FOREGROUND_REMOVE)
        OrbitTileService.refresh(this)
    }
    override fun onRevoke() {AndroidCore.vpnJobs.execute {shutdown("Разрешение VPN отозвано");stopSelf()}}
    override fun onDestroy() {AndroidCore.vpnJobs.execute {if(device!=null)shutdown()};super.onDestroy()}
}
