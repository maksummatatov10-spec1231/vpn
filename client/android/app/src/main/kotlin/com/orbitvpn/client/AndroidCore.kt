package com.orbitvpn.client

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.SystemClock
import android.util.AtomicFile
import android.util.Base64
import okhttp3.ConnectionPool
import okhttp3.Credentials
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
import java.net.Inet6Address
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.UUID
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
    private const val SNIFF_DESTINATION="orbitDestinationSniffProtocols"
    private val sniffProtocols=listOf("http","tls","quic")
    private val captureProtocols=setOf("http","socks","mixed","tun")
    private val outboundProtocols = setOf("vless", "vmess", "trojan", "shadowsocks", "hysteria", "socks", "http")
    private val auxiliaryProtocols = setOf("freedom", "blackhole", "dns", "loopback")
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
        val destinationProtocols=linkedSetOf<String>()
        fun addProtocols(protocols:JSONArray?) {
            if(protocols==null) return
            for(i in 0 until protocols.length()) {
                val protocol=protocols.opt(i) as? String ?: continue
                if(protocol in sniffProtocols) destinationProtocols.add(protocol)
            }
        }
        addProtocols(candidate.optJSONArray(SNIFF_DESTINATION))
        val tags=linkedSetOf<String>()
        fun addTag(tag:String) {
            if(tags.size<128 && tag.isNotEmpty() && tag.length<=128 && tag.none { it=='\r'||it=='\n'||it=='\u0000' }) tags.add(tag)
        }
        candidate.optJSONArray("orbitInboundTags")?.let { old ->
            for (i in 0 until old.length()) (old.opt(i) as? String)?.let(::addTag)
        }
        candidate.optJSONArray("inbounds")?.let { inbounds ->
            for (i in 0 until inbounds.length()) {
                val inbound=inbounds.optJSONObject(i) ?: continue
                if(inbound.optString("protocol") in captureProtocols) {
                    addTag(inbound.optString("tag"))
                    val sniff=inbound.optJSONObject("sniffing")
                    if(sniff!=null && sniff.opt("enabled")==true && sniff.opt("routeOnly")==false) addProtocols(sniff.optJSONArray("destOverride"))
                }
            }
        }
        if(tags.isNotEmpty()) config.put("orbitInboundTags",JSONArray(tags.toList()))
        if(destinationProtocols.isNotEmpty()) config.put(SNIFF_DESTINATION,JSONArray(destinationProtocols.toList()))
        if(!safe(config))return null
        val outs=config.optJSONArray("outbounds")?:return null
        if(outs.length() !in 1..128 || !safeLoopback(config,outs,tags))return null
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
    // Loopback is an internal redispatch. Its first rule must send it to a
    // terminal balancer that cannot select another loopback or itself.
    private fun safeLoopback(config:JSONObject, outs:JSONArray, aliases:Set<String>):Boolean {
        fun canonical(obj:JSONObject?,vararg names:String) = obj==null || obj.keys().asSequence().none { key -> names.any {it!=key && it.equals(key,true)} }
        fun text(obj:JSONObject?,key:String) = (obj?.opt(key) as? String).orEmpty()
        val all=(0 until outs.length()).map { outs.optJSONObject(it) ?: return false }
        if(all.any {!canonical(it,"protocol")})return false
        val loops=all.filter {text(it,"protocol")=="loopback"}
        if(loops.isEmpty())return true
        val loop=loops.singleOrNull() ?: return false
        if(loop.length()!=3 || text(loop,"tag").isEmpty())return false
        val settings=loop.optJSONObject("settings") ?: return false
        val tag=text(settings,"inboundTag")
        if(settings.length()!=1 || tag.isEmpty() || tag in aliases || tag=="http" || tag=="tun")return false
        val dns=config.optJSONObject("dns")
        if(!canonical(dns,"tag","servers") || text(dns,"tag")==tag)return false
        dns?.optJSONArray("servers")?.let { servers ->
            for(i in 0 until servers.length()) {
                val server=servers.optJSONObject(i)
                if(!canonical(server,"tag") || text(server,"tag")==tag)return false
            }
        }
        val routing=config.optJSONObject("routing") ?: return false
        if(!canonical(routing,"rules","balancers","script") || !routing.isNull("script"))return false
        val first=routing.optJSONArray("rules")?.optJSONObject(0) ?: return false
        val inbound=first.optJSONArray("inboundTag") ?: return false
        val target=text(first,"balancerTag")
        if(first.length()!=3 || text(first,"type")!="field" || inbound.length()!=1 || inbound.opt(0)!=tag || target.isEmpty())return false
        val protocols=mutableMapOf<String,String>()
        for(out in all) {
            if(!canonical(out,"tag","proxySettings") || !out.isNull("proxySettings"))return false
            val name=text(out,"tag")
            if(name.isNotEmpty() && protocols.put(name,text(out,"protocol"))!=null)return false
        }
        val balancers=routing.optJSONArray("balancers") ?: return false
        var found=false
        for(i in 0 until balancers.length()) {
            val b=balancers.optJSONObject(i) ?: return false
            if(!canonical(b,"tag","selector","fallbackTag"))return false
            val prefixes=b.optJSONArray("selector") ?: return false
            val selectors=(0 until prefixes.length()).map { prefixes.opt(it) as? String ?: return false }
            if(selectors.isEmpty() || selectors.any {it.isEmpty() || ',' in it})return false
            if(text(b,"tag")!=target)continue
            if(found)return false
            found=true
            val fallback=text(b,"fallbackTag")
            if(fallback.isNotEmpty() && (protocols[fallback] ?: "") !in outboundProtocols)return false
            val matched=protocols.filterKeys { name -> selectors.any {name.startsWith(it)} }.values
            if(matched.isEmpty() || matched.any {it !in outboundProtocols})return false
        }
        return found
    }
    private fun decode64(s: String): String? = sequenceOf(Base64.DEFAULT,Base64.URL_SAFE).mapNotNull { mode -> runCatching { String(Base64.decode(s, mode),Charsets.UTF_8) }.getOrNull() }.firstOrNull()
    fun import(context: Context, request: JSONObject): JSONObject {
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
        } else {
          bootstrap(context)
          for(part in raw.lineSequence()) {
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
        }
        require(profiles.length()>0){"Не найдено поддерживаемых открытых профилей Xray"}
        return JSONObject().put("profiles",profiles).put("skipped",skipped)
    }

    private fun trustedSniffing(destinationProtocols:JSONArray?)=JSONObject().put("enabled",true)
        .put("routeOnly",destinationProtocols==null).put("destOverride",destinationProtocols ?: JSONArray(sniffProtocols))

    fun prepareConfig(config: JSONObject, routing: Boolean, fd: Int, assetDir: String): JSONObject {
        val p=extract(JSONObject(config.toString()))?:error("Некорректный профиль Xray")
        val clean=p.getJSONObject("config")
        val inboundTags=clean.remove("orbitInboundTags") as? JSONArray
        val destinationProtocols=clean.remove(SNIFF_DESTINATION) as? JSONArray
        if(routing && inboundTags!=null) rebindImportedRules(clean,inboundTags,"tun")
        if(!routing) {
            listOf("routing","dns","observatory","burstObservatory").forEach(clean::remove)
            clean.put("outbounds",JSONArray().put(clean.getJSONArray("outbounds").getJSONObject(0)))
        }
        val tun=JSONObject().put("tag","tun").put("protocol","tun").put("settings",JSONObject().put("name","orbit0").put("mtu",1500))
            .put("sniffing",trustedSniffing(destinationProtocols))
        return clean.put("inbounds",JSONArray().put(tun)).put("log",JSONObject().put("loglevel","none"))
            .put("env",JSONObject().put("xray.tun.fd",fd.toString()).put("xray.location.asset",assetDir))
    }
    private fun rebindImportedRules(config:JSONObject, tags:JSONArray, captureTag:String) {
        val rules=config.optJSONObject("routing")?.optJSONArray("rules") ?: return
        val aliases=(0 until tags.length()).map {tags.optString(it)}.toMutableSet()
        val dns=config.optJSONObject("dns")
        dns?.optString("tag")?.let { aliases.remove(it) }
        dns?.optJSONArray("servers")?.let { servers ->
            for(i in 0 until servers.length()) servers.optJSONObject(i)?.optString("tag")?.let { aliases.remove(it) }
        }
        for(i in 0 until rules.length()) {
            val rule=rules.optJSONObject(i) ?: continue
            val inbound=rule.optJSONArray("inboundTag") ?: continue
            val refs=(0 until inbound.length()).map {inbound.optString(it)}
            if(refs.any {it in aliases}) rule.put("inboundTag", JSONArray((refs.filterNot {it in aliases}+captureTag).distinct()))
        }
    }
    // Android sends browser DNS packets to the addresses advertised by the VPN,
    // not to the servers in Xray's JSON. Match the profile's unconditional IP
    // resolvers when present; requests still pass through the profile's rules.
    // A domain-specific resolver or a DoH URL is not an Android DNS address.
    fun tunnelDns(config:JSONObject,routing:Boolean):List<InetAddress> {
        val servers=if(routing) config.optJSONObject("dns")?.optJSONArray("servers") else null
        fun numericAddress(value:String):InetAddress? {
            if(':' in value) {
                // The colon makes this an IPv6 literal; never resolve a hostname here.
                if(!value.matches(Regex("[0-9a-fA-F:.]+"))) return null
                return runCatching { InetAddress.getByName(value) }.getOrNull()
            }
            val bytes=value.split('.')
            if(bytes.size!=4 || bytes.any { it.length !in 1..3 || it.any { c -> c !in '0'..'9' } || it.toInt()>255 }) return null
            return InetAddress.getByAddress(bytes.map {it.toInt().toByte()}.toByteArray())
        }
        val configured=(0 until (servers?.length() ?: 0)).asSequence().mapNotNull { i ->
            val raw=when(val server=servers?.opt(i)) {
                is String -> server
                is JSONObject -> {
                    if((server.has("domains") && server.optJSONArray("domains")?.length()!=0) ||
                        server.optBoolean("skipFallback") || server.optInt("port",53)!=53) return@mapNotNull null
                    server.opt("address") as? String ?: return@mapNotNull null
                }
                else -> return@mapNotNull null
            }
            numericAddress(raw)?.takeUnless {
                it.isAnyLocalAddress || it.isLoopbackAddress || it.isLinkLocalAddress || it.isMulticastAddress
            }
        }.distinct().take(4).toList()
        return configured.ifEmpty {
            listOf("1.1.1.1","2606:4700:4700::1111").mapNotNull(::numericAddress)
        }
    }

    // Snapshot before establishing the tunnel. DNS published by the VPN
    // itself is not usable to bootstrap its outbound server connection.
    fun bootstrapDns(context:Context):String? {
        val connectivity=context.getSystemService(ConnectivityManager::class.java) ?: return null
        val network=connectivity.activeNetwork ?: return null
        if(connectivity.getNetworkCapabilities(network)?.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)!=true) return null
        val link=connectivity.getLinkProperties(network) ?: return null
        // Do not replace Android's Private DNS with plaintext UDP.
        if(android.os.Build.VERSION.SDK_INT>=28 && link.isPrivateDnsActive) return null
        val dns=link.dnsServers.firstOrNull { !it.isAnyLocalAddress && !it.isLoopbackAddress && !it.isLinkLocalAddress && !it.isMulticastAddress } ?: return null
        val address=dns.hostAddress ?: return null
        return if(dns is Inet6Address) "[$address]:53" else "$address:53"
    }

    fun start(context: Context, config: JSONObject, bootstrapDns: String?, protect: (Int)->Boolean) = synchronized(operations) {
        bootstrap(context)
        protector=protect
        try {
            if(bootstrapDns!=null) {
                val callback=controller ?: error("Не удалось подготовить защиту сокетов")
                val dns=library.methods.single {it.name=="setDNS" && it.parameterCount==2}
                dns.invoke(null,callback,bootstrapDns)
            }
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

    fun directProbe(request: JSONObject): JSONObject {
        val method=request.optString("method","tcp")
        val host=request.optString("host");val port=request.optInt("port");val attempts=request.optInt("attempts",1).coerceIn(1,3)
        require(validHost(host)&&(method!="tcp"||port in 1..65535)){"Неверный адрес сервера"}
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
                            (Regex("time[=<]([0-9.]+)").find(process.inputStream.bufferedReader().use {it.readText()})?.groupValues?.get(1)?.toDoubleOrNull()?.toLong()?:throw IOException("ICMP: ответ не распознан")).coerceAtLeast(1)
                        } finally {process.destroy()}
                    }
                    else -> error("Этот метод проверки не поддерживается")
                }
            }.getOrElse { e -> reason=when(e){is java.net.UnknownHostException->"DNS: адрес не найден";is java.net.SocketTimeoutException->"TCP: тайм-аут";is java.net.ConnectException->"TCP: порт не ответил";else->e.message?:"Нет ответа"};null }
            samples.put(sample?:JSONObject.NULL)
        }
        return JSONObject().put("method",method).put("samples",samples).put("elapsed",SystemClock.elapsedRealtime()-start).put("reason",reason)
    }

    /** Only invoked in :probe. Its managed core must never be the VPN core. */
    fun proxyProbe(context: Context, request: JSONObject, base: OkHttpClient = OkHttpClient()): JSONObject {
        val method=request.optString("method")
        require(method=="get" || method=="head") { "Неизвестный метод HTTPS-проверки" }
        val attempts=request.optInt("attempts",1).coerceIn(1,3)
        var target=request.optString("url").trim().ifEmpty {PRIMARY}
        val url=target.toHttpUrlOrNull()
        require(url?.isHttps==true && url.username.isEmpty() && url.password.isEmpty()) {"Нужен HTTPS URL без логина и пароля"}
        val started=SystemClock.elapsedRealtime()
        val validated=extract(request.getJSONObject("config")) ?: error("Некорректный профиль Xray")
        val routed=request.optBoolean("profileRoute")
        val clean=validated.getJSONObject("config")
        val tags=clean.remove("orbitInboundTags") as? JSONArray
        val destinationProtocols=clean.remove(SNIFF_DESTINATION) as? JSONArray
        val outbound=clean.getJSONArray("outbounds").getJSONObject(0)
        val loopback=InetAddress.getByName("127.0.0.1")
        val port=ServerSocket(0,1,loopback).use {it.localPort}
        val password=UUID.randomUUID().toString()
        val authorization=Credentials.basic("orbit",password)
        val inSettings=JSONObject().put("accounts",JSONArray().put(JSONObject().put("user","orbit").put("pass",password)))
        val config=if(routed) {
            if(tags!=null) rebindImportedRules(clean,tags,"http")
            clean.put("env",JSONObject().put("xray.location.asset",assets(context).absolutePath))
        } else JSONObject().put("outbounds",JSONArray().put(outbound))
        val inbound=JSONObject().put("listen","127.0.0.1").put("port",port).put("tag","http").put("protocol","http").put("settings",inSettings)
        if(routed) inbound.put("sniffing",trustedSniffing(destinationProtocols))
        config.put("log",JSONObject().put("loglevel","none")).put("inbounds",JSONArray().put(inbound))
        val pool=ConnectionPool(0,1,TimeUnit.SECONDS)
        val client=base.newBuilder().proxy(java.net.Proxy(java.net.Proxy.Type.HTTP,InetSocketAddress(loopback,port)))
            .proxyAuthenticator { _, response ->
                if (response.request.header("Proxy-Authorization")!=null) null
                else response.request.newBuilder().header("Proxy-Authorization",authorization).build()
            }.connectionPool(pool).followRedirects(false).followSslRedirects(false).retryOnConnectionFailure(false)
            .callTimeout(4500,TimeUnit.MILLISECONDS).connectTimeout(3500,TimeUnit.MILLISECONDS).build()
        val samples=JSONArray();var reason=""
        fun sample(testUrl:String): Pair<Long?, String> {
            val now=SystemClock.elapsedRealtime()
            return try {
                val req=Request.Builder().url(testUrl).method(method.uppercase(),null).header("User-Agent","OrbitVPN/0.2").build()
                client.newCall(req).execute().use { res ->
                    if(res.code in 200..399) (SystemClock.elapsedRealtime()-now).coerceAtLeast(1) to ""
                    else null to "Тестовый сайт: HTTP ${res.code}"
                }
            } catch(e: IOException) {
                null to when(e) {
                    is javax.net.ssl.SSLException -> "HTTPS: ошибка TLS-сертификата или рукопожатия"
                    is java.io.InterruptedIOException -> "HTTPS: тайм-аут"
                    is java.net.ConnectException -> "Xray: локальный прокси не запустился"
                    else -> "Xray не получил ответ через профиль"
                }
            }
        }
        bootstrap(context)
        try {
            val reply=invoke("runXray",JSONObject().put("xrayJson",config.toString()))
            require(reply.optBoolean("success")) { "Xray не запустил профиль: проверьте конфигурацию и транспорт" }
            var fallback=target==PRIMARY
            repeat(attempts) {
                var (ms,why)=sample(target)
                if(ms==null && fallback) {
                    fallback=false
                    val (alt,altReason)=sample(BACKUP)
                    if(alt!=null) { target=BACKUP;ms=alt;why="" }
                    else why="$why · резервный URL: $altReason"
                }
                if(ms==null) reason=why
                samples.put(ms?:JSONObject.NULL)
            }
        } finally {
            pool.evictAll()
            runCatching { invoke("stopXray") }
        }
        return JSONObject().put("method",method).put("samples",samples)
            .put("elapsed",SystemClock.elapsedRealtime()-started).put("reason",reason)
            .apply { if(routed) put("scope","profile") }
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
