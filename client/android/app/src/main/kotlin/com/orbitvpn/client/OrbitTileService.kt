package com.orbitvpn.client

import android.app.PendingIntent
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.graphics.drawable.Icon
import android.net.VpnService
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import android.widget.Toast
import org.json.JSONObject
import java.lang.ref.WeakReference

/** The tile and Flutter activity control the same foreground VPN service. */
class OrbitTileService : TileService() {
    private var handlingClick = false

    override fun onTileAdded() {
        super.onTileAdded()
        render()
    }

    override fun onStartListening() {
        super.onStartListening()
        listener = WeakReference(this)
        render()
    }

    override fun onStopListening() {
        if (listener?.get() === this) listener = null
        super.onStopListening()
    }

    override fun onClick() {
        super.onClick()
        if (handlingClick || OrbitVpnService.changing) return
        if (isLocked) unlockAndRun { if (!isLocked) toggle() } else toggle()
    }

    private fun toggle() {
        if (handlingClick || OrbitVpnService.changing) return
        handlingClick = true
        render()
        if (OrbitVpnService.snapshot.active.isNotEmpty()) {
            OrbitVpnService.disconnect(applicationContext).whenComplete { _, failure ->
                main.post { finishClick(if (failure == null) null else "Не удалось отключить VPN") }
            }
            return
        }
        AndroidCore.jobs.execute {
            val profile = runCatching { selectedProfile(applicationContext) }.getOrNull()
            main.post {
                if (profile == null) {
                    finishClick("Сначала выберите сервер в Orbit VPN")
                    open(MainActivity::class.java)
                } else if (VpnService.prepare(this) != null) {
                    finishClick()
                    open(TileConnectActivity::class.java)
                } else {
                    OrbitVpnService.connect(applicationContext, profile).whenComplete { _, failure ->
                        main.post {
                            if (Build.VERSION.SDK_INT >= 31 && failure is android.app.ForegroundServiceStartNotAllowedException) {
                                // Some Android builds restrict starting a VPN from a bound tile.
                                finishClick()
                                open(TileConnectActivity::class.java)
                            } else finishClick(if (failure == null) null else "Не удалось подключить VPN. Откройте Orbit VPN.")
                        }
                    }
                }
            }
        }
    }

    @Suppress("DEPRECATION")
    private fun open(activity: Class<*>) {
        val intent = Intent(this, activity).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
        if (Build.VERSION.SDK_INT >= 34) {
            startActivityAndCollapse(PendingIntent.getActivity(this, 64, intent, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
        } else startActivityAndCollapse(intent)
    }

    private fun finishClick(message: String? = null) {
        handlingClick = false
        if (message != null) Toast.makeText(this, message, Toast.LENGTH_SHORT).show()
        render()
    }

    private fun render() {
        val tile = qsTile ?: return
        val state = OrbitVpnService.snapshot
        val active = state.active.isNotEmpty()
        val busy = handlingClick || OrbitVpnService.changing
        val label = if (active && !isLocked) state.label.ifBlank { getString(R.string.orbit_tile_name) }
                    else getString(R.string.orbit_tile_name)
        val detail = getString(when {
            busy -> R.string.orbit_tile_working
            active -> R.string.orbit_tile_on
            else -> R.string.orbit_tile_off
        })
        tile.label = label
        tile.contentDescription = "$label. $detail"
        if (Build.VERSION.SDK_INT >= 29) tile.subtitle = detail
        tile.state = when {
            busy -> Tile.STATE_UNAVAILABLE
            active -> Tile.STATE_ACTIVE
            else -> Tile.STATE_INACTIVE
        }
        tile.icon = Icon.createWithResource(this, if (active) R.drawable.orbit_tile_on else R.drawable.orbit_tile_off)
        tile.updateTile()
    }

    companion object {
        private val main = Handler(Looper.getMainLooper())
        private var listener: WeakReference<OrbitTileService>? = null

        fun refresh(context: Context) {
            val app = context.applicationContext
            main.post {
                val service = listener?.get()
                if (service != null) service.render()
                else runCatching { requestListeningState(app, ComponentName(app, OrbitTileService::class.java)) }
            }
        }

        /** Reuse the last selected profile, without performing a catalog scan in Quick Settings. */
        internal fun selectedProfile(context: Context): JSONObject? {
            val raw = AndroidCore.load(context)
            if (raw == "null") return null
            val catalog = JSONObject(raw)
            val id = catalog.optString("selected")
            if (id.isBlank()) return null
            val groups = catalog.optJSONArray("groups") ?: return null
            for (i in 0 until groups.length()) {
                val group = groups.optJSONObject(i) ?: continue
                val servers = group.optJSONArray("servers") ?: continue
                for (j in 0 until servers.length()) {
                    val server = servers.optJSONObject(j) ?: continue
                    if (server.optString("id") != id || server.optString("protocol") == "openvpn") continue
                    val config = server.optJSONObject("config") ?: return null
                    return JSONObject().put("id", id).put("name", server.optString("name"))
                        .put("routing", group.optBoolean("routing", true)).put("config", config)
                }
            }
            return null
        }
    }
}
