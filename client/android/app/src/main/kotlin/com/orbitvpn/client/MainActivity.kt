package com.orbitvpn.client

import android.app.Activity
import android.app.StatusBarManager
import android.content.ComponentName
import android.graphics.drawable.Icon
import android.os.Build
import android.content.Intent
import android.net.VpnService
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodCall
import io.flutter.plugin.common.MethodChannel
import org.json.JSONObject

class MainActivity : FlutterActivity() {
    private var permission: Pair<JSONObject,MethodChannel.Result>?=null
    override fun configureFlutterEngine(flutterEngine:FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        MethodChannel(flutterEngine.dartExecutor.binaryMessenger,"orbit/android").setMethodCallHandler(::handle)
    }
    private fun handle(call:MethodCall,result:MethodChannel.Result) {
        val text=(call.arguments as? String)?:"{}"
        when(call.method) {
            "addTile" -> {
                if (Build.VERSION.SDK_INT < 33) { result.success("\"manual\""); return }
                try {
                    getSystemService(StatusBarManager::class.java).requestAddTileService(
                        ComponentName(this, OrbitTileService::class.java), getString(R.string.orbit_tile_name),
                        Icon.createWithResource(this, R.drawable.orbit_tile_off), mainExecutor
                    ) { code ->
                        result.success(when (code) {
                            StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_ADDED -> "\"added\""
                            StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_ALREADY_ADDED -> "\"exists\""
                            StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_NOT_ADDED -> "\"cancelled\""
                            else -> "\"manual\""
                        })
                    }
                } catch (_: Exception) { result.success("\"manual\"") }
            }
            "connect" -> {
                if(permission!=null){result.error("busy","Запрос VPN уже открыт",null);return}
                try {
                    val data=JSONObject(text)
                    val prepare=VpnService.prepare(this)
                    if(prepare==null) connect(data,result)
                    else {permission=Pair(data,result);@Suppress("DEPRECATION") startActivityForResult(prepare,743)}
                } catch(t:Exception){failure(result,t)}
            }
            "disconnect" -> OrbitVpnService.disconnect(applicationContext).whenComplete {state,error->
                runOnUiThread {if(error==null)result.success(state.toString())else failure(result,error)}
            }
            "ping" -> {
                try {
                    val request=JSONObject(text)
                    if(request.optString("method") in setOf("head","get")) {
                        val first=request.getJSONObject("config").getJSONArray("outbounds").getJSONObject(0)
                        request.put("config",JSONObject().put("outbounds",org.json.JSONArray().put(first)))
                        OrbitProbeService.request(applicationContext,request.toString()) {answer,error->
                            if(error==null) result.success(answer) else result.error("probe",error,null)
                        }
                    } else AndroidCore.jobs.execute {
                        try {val answer=AndroidCore.directProbe(request).toString();runOnUiThread {result.success(answer)}}
                        catch(e:Exception){runOnUiThread {failure(result,e)}}
                    }
                } catch(e:Exception) {failure(result,e)}
            }
            "status", "load", "save", "import", "install" -> AndroidCore.jobs.execute {
                try {
                    val answer=when(call.method){
                        "status","install" -> OrbitVpnService.snapshot.json().toString()
                        "load" -> AndroidCore.load(applicationContext)
                        "save" -> AndroidCore.save(applicationContext,text)
                        "import" -> AndroidCore.import(applicationContext,JSONObject(text)).toString()
                        else -> error("Неизвестная команда")
                    }
                    runOnUiThread { result.success(answer) }
                } catch(t:Exception) {runOnUiThread {failure(result,t)} }
            }
            else -> result.notImplemented()
        }
    }
    private fun connect(data:JSONObject,r:MethodChannel.Result) {
        OrbitVpnService.connect(applicationContext,data).whenComplete {answer,error ->
            runOnUiThread {if(error==null)r.success(answer.toString()) else failure(r,error)}
        }
    }
    @Deprecated("Android VPN consent returns an activity result")
    override fun onActivityResult(code:Int,status:Int,data:Intent?) {
        super.onActivityResult(code,status,data)
        if(code!=743)return
        val p=permission?:return;permission=null
        if(status==Activity.RESULT_OK)connect(p.first,p.second)else p.second.error("permission","Разрешение VPN не выдано",null)
    }
    private fun failure(result:MethodChannel.Result,t:Throwable) {
        val e=t.cause?:t
        val message=when(e){
            is org.json.JSONException -> "Некорректный формат JSON"
            is java.lang.reflect.InvocationTargetException, is LinkageError -> "Ошибка запуска модуля Xray"
            else -> e.message?.take(220)?:"Ошибка VPN Android"
        }
        result.error("vpn",message,null)
    }
}
