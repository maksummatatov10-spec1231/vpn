package com.orbitvpn.client

import android.app.Service
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.os.Bundle
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.Message
import android.os.Messenger
import org.json.JSONObject
import java.util.concurrent.Executors

/** Private, bound service in a separate process: testing cannot stop the tunnel. */
class OrbitProbeService : Service() {
    companion object {
        private const val PROBE=1
        private val main=Handler(Looper.getMainLooper())
        private val jobs=Executors.newSingleThreadExecutor()

        internal fun binderPayload(request:JSONObject):String {
            // Only a first-node probe may discard the rest of the profile.
            // Routed probes need the same DNS, rules and fallback nodes as TUN.
            if(request.optBoolean("profileRoute")) return request.toString()
            val first=request.optJSONObject("config")?.optJSONArray("outbounds")?.optJSONObject(0)
                ?: return request.toString() // The probe validates malformed requests.
            return JSONObject(request.toString()).put("config",JSONObject()
                .put("outbounds",org.json.JSONArray().put(first))).toString()
        }

        internal fun request(context:Context, request:JSONObject, completed:(String?,String?)->Unit) {
            val input=binderPayload(request)
            val app=context.applicationContext
            var finished=false
            var bound=false
            lateinit var connection:ServiceConnection
            lateinit var timeout:Runnable
            fun finish(answer:String?,error:String?) {
                if(finished)return
                finished=true
                main.removeCallbacks(timeout)
                if(bound)app.unbindService(connection)
                completed(answer,error)
            }
            timeout=Runnable { finish(null,"HTTPS: модуль проверки не ответил за 30 секунд") }
            val response=Messenger(Handler(Looper.getMainLooper()) { message ->
                finish(message.data.getString("answer"),message.data.getString("error"));true
            })
            connection=object:ServiceConnection {
                override fun onServiceConnected(name:ComponentName, service:IBinder) {
                    if(finished)return
                    try {
                        Messenger(service).send(Message.obtain(null,PROBE).apply {
                            replyTo=response
                            data=Bundle().apply { putString("request",input) }
                        })
                    } catch (_: Exception) {finish(null,"Не удалось отправить профиль в модуль HTTPS-проверки")}
                }
                override fun onServiceDisconnected(name:ComponentName) {finish(null,"Модуль HTTPS-проверки завершился")}
                override fun onBindingDied(name:ComponentName) {onServiceDisconnected(name)}
                override fun onNullBinding(name:ComponentName) {onServiceDisconnected(name)}
            }
            if(input.toByteArray(Charsets.UTF_8).size>192*1024) {
                finish(null,"Конфигурация слишком велика для HTTPS-проверки");return
            }
            try {bound=app.bindService(Intent(app,OrbitProbeService::class.java),connection,Context.BIND_AUTO_CREATE)}
            catch (_: Exception) {finish(null,"Не удалось открыть модуль HTTPS-проверки");return}
            if(bound)main.postDelayed(timeout,30_000) else finish(null,"Модуль HTTPS-проверки недоступен")
        }
    }

    private val channel=Messenger(Handler(Looper.getMainLooper()) { message ->
        val reply=message.replyTo
        val input=message.data.getString("request")
        if(message.what==PROBE && reply!=null && input!=null) jobs.execute {
            val data=Bundle()
            try { data.putString("answer",AndroidCore.proxyProbe(applicationContext,JSONObject(input)).toString()) }
            catch(e:IllegalArgumentException) { data.putString("error",e.message ?: "Некорректная проверка") }
            catch(_:org.json.JSONException) { data.putString("error","Неверная конфигурация HTTPS-проверки") }
            catch(_:Exception) { data.putString("error","Не удалось запустить HTTPS-проверку в Xray") }
            runCatching { reply.send(Message.obtain(null,PROBE).apply {this.data=data}) }
        }
        true
    })
    override fun onBind(intent:Intent):IBinder = channel.binder
}
