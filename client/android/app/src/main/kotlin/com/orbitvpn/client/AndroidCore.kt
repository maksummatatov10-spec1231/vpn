package com.orbitvpn.client

import android.content.Context
import android.os.SystemClock
import android.util.AtomicFile
import android.util.Base64
import okhttp3.Dns
import okhttp3.HttpUrl
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.io.IOException
import java.lang.reflect.Proxy
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.Socket
import java.net.URLDecoder
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

private const val MAX_IMPORT = 2 * 1024 * 1024
private const val MAX_STORE = 20 * 1024 * 1024
private const val PRIMARY = "https://www.gstatic.com/generate_204"
private const val BACKUP = "https://cp.cloudflare.com/generate_204"

internal object AndroidCore {
    val jobs = Executors.newFixedThreadPool(16)
    val vpnJobs = Executors.newSingleThreadExecutor()
    private val operations = Any()
    private val persistence = Any()
    private val library by lazy {
        listOf("libXray.LibXray", "libxray.LibXray").firstNotNullOfOrNull { runCatching { Class.forName(it) }.getOrNull() }
            ?: error("Модуль libXray не найден в APK")
    }
    @Volatile private var booted = false
    @Volatile private var protector: ((Int) -> Boolean)? = null
    @Volatile private var controller: Any? = null
    private val outboundProtocols = setOf("vless", "vmess", "trojan", "shadowsocks", "hysteria", "socks", "http")
    private val auxiliaryProtocols = setOf("freedom", "blackhole", "dns")
    private val prohibited = setOf("certificatefile", "keyfile", "masterkeylog", "echserverkeys", "echsockopt", "echkeyset", "echforcequery", "masquerade", "customfile", "filename", "redirect", "sendthrough", "downloadsettings", "interface", "tproxy", "acceptproxyprotocol", "verifyclientcertificate", "dialerproxy", "unix", "securitykeyfile", "file")

    fun bootstrap(context: Context) = synchronized(operations) {
        if (booted) return@synchronized
        val c = context.applicationContext
        Class.forName("go.Seq").methods.firstOrNull { it.name == "setContext" && it.parameterCount == 1 }?.invoke(null, c)
        val method = library.methods.single { it.name == "registerDialerController" && it.parameterCount == 1 }
        val kind = method.parameterTypes[0]
        val callback=Proxy.newProxyInstance(kind.classLoader, arrayOf(kind)) { obj, m, arg ->
            when (m.name) {
                "protectFd" -> protector?.invoke((arg?.first() as Number).toInt()) ?: true
                "hashCode" -> System.identityHashCode(obj)
                "equals" -> obj === arg?.firstOrNull()
                "toString" -> "OrbitSocketProtector"
                else -> null
            }
        }
        method.invoke(null, callback)
        controller=callback
        booted=true
    }

    private fun invoke(method: String, payload: JSONObject = JSONObject()): JSONObject {
        val request = JSONObject().put("apiVersion",3).put("method",method).put("payload",payload)
        val answer = library.getMethod("invoke", String::class.java).invoke(null, request.toString()) as String
        return JSONObject(answer)
    }

    fun load(context: Context): String = synchronized(persistence) {
        val file=AtomicFile(File(context.filesDir,"profiles.json"))
        try { file.openRead().use { readBounded(it, MAX_STORE) } } catch (_: java.io.FileNotFoundException) { "null" }
    }
    fun save(context: Context, payload: String): String = synchronized(persistence) {
        val bytes=payload.toByteArray(Charsets.UTF_8)
        require(bytes.size<=MAX_STORE && JSONObject(payload).has("groups")){"Профили превышают допустимый размер"}
        val file=AtomicFile(File(context.filesDir,"profiles.json"))
        val stream=file.startWrite()
        try { stream.write(bytes);file.finishWrite(stream) } catch (t: Throwable) {file.failWrite(stream);throw t}
        "true"
    }

    private fun validHost(host: String) = host.length in 1..253 && (host.matches(Regex("[0-9a-fA-F:]+")) && ':' in host || host.trimEnd('.').split('.').all { it.matches(Regex("[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?")) })
    private fun safe(value: Any?, depth: Int = 0): Boolean {
        if(depth>48)return false
        return when(value) {
            is JSONObject -> value.keys().asSequence().all { it.lowercase() !in prohibited && safe(value.opt(it),depth+1) }
            is JSONArray -> (0 until value.length()).all { safe(value.opt(it),depth+1) }
            is String -> !value.startsWith("ext:") && '\u0000' !in value
            else -> true
        }
    }
    private fun extract(candidate: JSONObject): JSONObject? {
        val config=JSONObject()
        for(key in listOf("outbounds","routing","dns","observatory","burstObservatory")) {
            if(!candidate.isNull(key)) config.put(key,candidate.opt(key))
        }
        if(!safe(config))return null
        val outs=config.optJSONArray("outbounds")?:return null
        if(outs.length() !in 1..128)return null
        var result: JSONObject?=null
        for(index in 0 until outs.length()) {
            val o=outs.optJSONObject(index)?:return null
            val proto=o.optString("protocol")
            if(proto in auxiliaryProtocols && index!=0)continue
            if(proto !in outboundProtocols)return null
            val settings=o.optJSONObject("settings")?:return null
            val target=settings.optJSONArray("vnext")?.optJSONObject(0)?:settings.optJSONArray("servers")?.optJSONObject(0)?:settings
            val host=target.optString("address").trim('[',']');val port=target.optInt("port")
            if(!validHost(host)||port !in 1..65535)return null
            if(index==0) {
                val stream=o.optJSONObject("streamSettings")?:JSONObject()
                val name=candidate.optString("remarks").ifBlank { candidate.optString("name").ifBlank { host } }
                result=JSONObject().put("name",name.take(120)).put("host",host).put("port",port).put("protocol",proto)
                    .put("network",stream.optString("network","tcp")).put("security",stream.optString("security","none")).put("config",config)
            }
        }
        return result
    }
    private fun decode64(s: String): String? = sequenceOf(Base64.DEFAULT,Base64.URL_SAFE).mapNotNull { mode -> runCatching { String(Base64.decode(s, mode),Charsets.UTF_8) }.getOrNull() }.firstOrNull()
    fun import(context: Context, request: JSONObject): JSONObject {
        bootstrap(context)
        var raw=if(request.optBoolean("subscription"))fetch(request.optString("text"),request.optString("userAgent")) else request.optString("text")
        require(raw.toByteArray(Charsets.UTF_8).size<=MAX_IMPORT){"Файл больше 2 МБ"}
        raw=raw.trim().trimStart('\uFEFF').lineSequence().dropWhile {it.isBlank()||it.startsWith("#")}.joinToString("\n").trim()
        if("://" !in raw && !raw.startsWith('{') && !raw.startsWith('['))raw=decode64(raw.filterNot(Char::isWhitespace))?.takeIf { "://" in it } ?:raw
        val profiles=JSONArray();var skipped=0
        fun add(candidate: JSONObject?) {
            val p=candidate?.let(::extract)
            if(p==null || profiles.length()>=1500)skipped++ else profiles.put(p)
        }
        if(raw.startsWith('{') || raw.startsWith('[')) {
            if(raw.startsWith('{')) add(JSONObject(raw)) else {val list=JSONArray(raw);for(i in 0 until list.length())add(list.optJSONObject(i))}
        } else for(part in raw.lineSequence()) {
            val line=part.trim()
            if(line.isEmpty()||line.startsWith('#'))continue
            if(profiles.length()>=1500){skipped++;continue}
            val converted=runCatching {
                val response=invoke("convertShareLinksToXrayJson",JSONObject().put("text",line));if(!response.optBoolean("success"))return@runCatching null
                val cfg=response.optJSONObject("data")?.optString("xrayJson")?.takeIf(String::isNotBlank)?.let(::JSONObject) ?: return@runCatching null
                val fragment=line.substringAfter('#',"")
                var name=if(fragment.isEmpty())"" else URLDecoder.decode(fragment.replace("+","%2B"),"UTF-8")
                if(name.isBlank()&&line.startsWith("vmess://"))name=runCatching { JSONObject(decode64(line.removePrefix("vmess://").substringBefore('?').substringBefore('#'))!!).optString("ps") }.getOrDefault("")
                cfg.put("remarks",name)
            }.getOrNull()
            add(converted)
        }
        require(profiles.length()>0){"Не найдено поддерживаемых открытых профилей Xray"}
        return JSONObject().put("profiles",profiles).put("skipped",skipped)
    }

    fun prepareConfig(config: JSONObject, routing: Boolean, fd: Int, assetDir: String): JSONObject {
        val p=extract(config)?:error("Некорректный профиль Xray")
        val clean=p.getJSONObject("config")
        if(!routing) {
            listOf("routing","dns","observatory","burstObservatory").forEach(clean::remove)
            clean.put("outbounds",JSONArray().put(clean.getJSONArray("outbounds").getJSONObject(0)))
        }
        val tun=JSONObject().put("tag","tun").put("protocol","tun").put("settings",JSONObject().put("name","orbit0").put("mtu",1500))
            .put("sniffing",JSONObject().put("enabled",true).put("routeOnly",true).put("destOverride",JSONArray(listOf("http","tls","quic"))))
        return clean.put("inbounds",JSONArray().put(tun)).put("log",JSONObject().put("loglevel","none"))
            .put("env",JSONObject().put("xray.tun.fd",fd.toString()).put("xray.location.asset",assetDir))
    }
    fun start(context: Context, config: JSONObject, protect: (Int)->Boolean) = synchronized(operations) {
        bootstrap(context)
        protector=protect
        val callback=controller ?: error("Не удалось подготовить защиту сокетов")
        val dns=library.methods.single {it.name=="setDNS" && it.parameterCount==2}
        try {
            dns.invoke(null,callback,"1.1.1.1:53")
            val result=invoke("runXray",JSONObject().put("xrayJson",config.toString()))
            require(result.optBoolean("success")){"Xray отклонил конфигурацию TUN: проверьте сервер, DNS и правила"}
        } catch (t:Throwable) { stop();throw t }
    }
    fun stop() = synchronized(operations) {
        if(booted) {runCatching {invoke("stopXray")};runCatching {library.getMethod("resetDNS").invoke(null)};protector=null}
    }
    fun assets(context: Context): File {
        val dir=File(context.filesDir,"xray-v26.11.9").apply { mkdirs() }
        for(name in listOf("geoip.dat","geosite.dat")) {
            val file=File(dir,name)
            if(!file.isFile) {val atomic=AtomicFile(file);val dst=atomic.startWrite();try {context.assets.open("xray/$name").use {it.copyTo(dst)};atomic.finishWrite(dst)} catch(t:Throwable){atomic.failWrite(dst);throw t}}
        }
        return dir
    }

    fun probe(context: Context, request: JSONObject): JSONObject {
        val method=request.optString("method","tcp").let { if(it=="get")"head" else it }
        val host=request.optString("host");val port=request.optInt("port");val attempts=request.optInt("attempts",1).coerceIn(1,3)
        require(validHost(host)&&port in 1..65535){"Неверный адрес сервера"}
        val start=SystemClock.elapsedRealtime();var reason="";val samples=JSONArray()
        for(i in 0 until attempts) {
            val t=SystemClock.elapsedRealtime()
            val sample=runCatching {
                when(method) {
                    "tcp" -> Socket().use { s -> s.connect(InetSocketAddress(host,port),2400);(SystemClock.elapsedRealtime()-t).coerceAtLeast(1) }
                    "icmp" -> {
                        val bin=if(':' in host)"/system/bin/ping6" else "/system/bin/ping"
                        val process=ProcessBuilder(bin,"-n","-c","1","-W","2",host).redirectErrorStream(true).start()
                        try { if(!process.waitFor(3,TimeUnit.SECONDS)||process.exitValue()!=0)throw IOException("ICMP: нет ответа")
                            (Regex("time[=<]([0-9.]+)").find(process.inputStream.bufferedReader().use {it.readText()})?.groupValues?.get(1)?.toDoubleOrNull()?.toLong()?:1L).coerceAtLeast(1)
                        } finally {process.destroy()}
                    }
                    "head" -> synchronized(operations) {
                        require(OrbitVpnService.snapshot.active.isEmpty()) { "Проверка других профилей через Xray на Android доступна до подключения" }
                        bootstrap(context)
                        val clean=extract(request.getJSONObject("config"))?.getJSONObject("config")?:error("Некорректный профиль Xray")
                        val target=request.optString("url",PRIMARY);require(target.toHttpUrlOrNull()?.isHttps==true){"Нужен HTTPS URL"}
                        fun test(url:String):Long? {
                            val payload=JSONObject().put("url",url).put("timeout",4).put("configs",JSONArray().put(JSONObject().put("xrayJson",clean.toString())))
                            val item=invoke("pingBatch",payload).optJSONObject("data")?.optJSONArray("results")?.optJSONObject(0)
                            return item?.takeIf {it.optBoolean("success")}?.optLong("delay")?.coerceAtLeast(1)
                        }
                        test(target)?: (if(i==0&&target==PRIMARY)test(BACKUP)else null) ?:throw IOException("Proxy: нет ответа по HTTPS")
                    }
                    else -> error("Этот метод проверки не поддерживается")
                }
            }.getOrElse { e -> reason=when(e){is java.net.UnknownHostException->"DNS: адрес не найден";is java.net.SocketTimeoutException->"TCP: тайм-аут";is java.net.ConnectException->"TCP: порт не ответил";else->e.message?:"Нет ответа"};null }
            samples.put(sample?:JSONObject.NULL)
        }
        return JSONObject().put("method",method).put("samples",samples).put("elapsed",SystemClock.elapsedRealtime()-start).put("reason",reason)
    }

    private val subscriptions=OkHttpClient.Builder().proxy(java.net.Proxy.NO_PROXY).followRedirects(false).followSslRedirects(false)
        .callTimeout(14,TimeUnit.SECONDS).dns(object : Dns {
            override fun lookup(hostname: String): List<InetAddress> = Dns.SYSTEM.lookup(hostname).filter(::publicIP).ifEmpty { throw java.net.UnknownHostException() }
        }).build()
    private fun publicIP(ip: InetAddress): Boolean {
        if(ip.isAnyLocalAddress||ip.isLoopbackAddress||ip.isLinkLocalAddress||ip.isSiteLocalAddress||ip.isMulticastAddress)return false
        val b=ip.address.map { it.toInt() and 255 }
        if(b.size==4)return b[0] !in listOf(0,10,127,169,224,255) && b[0]<224 && !(b[0]==100&&b[1] in 64..127) && !(b[0]==198&&b[1] in 18..19) && !(b[0]==192&&b[1]==0)
        return (b[0] and 0xe0)==0x20 && !(b[0]==0x20&&b[1]==0x02) && !(b[0]==0x20&&b[1]==1&&b[2]==0&&b[3]==0)
    }
    private fun fetch(raw:String,ua:String):String {
        var url=raw.trim().toHttpUrlOrNull()?:error("Нужна открытая HTTPS-подписка")
        fun check(u:HttpUrl){require(u.isHttps && u.port==443 && u.username.isEmpty() && u.password.isEmpty() && validHost(u.host)){"Нужна открытая HTTPS-подписка"}}
        repeat(5) {
            check(url)
            val request=Request.Builder().url(url).header("User-Agent",ua.take(512).ifBlank {"OrbitVPN/0.2"}).build()
            subscriptions.newCall(request).execute().use { response ->
                if(response.isRedirect){url=url.resolve(response.header("Location")?:"")?:error("Недопустимая переадресация");return@use}
                require(response.isSuccessful){"Подписка ответила HTTP ${response.code}"}
                return response.body?.byteStream()?.use {readBounded(it,MAX_IMPORT)}?:error("Подписка пуста")
            }
        }
        error("Слишком много переадресаций")
    }
    private fun readBounded(stream:java.io.InputStream, max:Int):String {
        val out=java.io.ByteArrayOutputStream();val chunk=ByteArray(16384)
        while(true){val n=stream.read(chunk);if(n<0)break;require(out.size()+n<=max){"Данные превышают допустимый размер"};out.write(chunk,0,n)}
        return out.toString("UTF-8")
    }
}
