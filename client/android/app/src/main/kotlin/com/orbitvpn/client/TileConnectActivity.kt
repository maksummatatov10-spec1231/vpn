package com.orbitvpn.client

import android.app.Activity
import android.content.Intent
import android.net.VpnService
import android.os.Bundle
import android.widget.Toast

/** Only the app's tile launches this screen, to get VPN consent or a foreground start. */
class TileConnectActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (savedInstanceState?.getBoolean("consent") == true) { waiting = true; return }
        val prepare = VpnService.prepare(this)
        if (prepare != null) {
            waiting = true
            @Suppress("DEPRECATION")
            startActivityForResult(prepare, 81)
        } else connect()
    }

    private var waiting = false
    override fun onSaveInstanceState(outState: Bundle) {
        outState.putBoolean("consent", waiting)
        super.onSaveInstanceState(outState)
    }

    @Deprecated("The VPN consent activity uses a result code")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != 81) return
        waiting = false
        if (resultCode == RESULT_OK) connect() else finish()
    }

    private fun connect() {
        AndroidCore.jobs.execute {
            val profile = runCatching { OrbitTileService.selectedProfile(applicationContext) }.getOrNull()
            runOnUiThread {
                if (isFinishing || isDestroyed) return@runOnUiThread
                if (profile == null) {
                    startActivity(Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP))
                    finish()
                } else if (OrbitVpnService.snapshot.active.isNotEmpty() || OrbitVpnService.changing) finish()
                else OrbitVpnService.connect(applicationContext, profile).whenComplete { _, error ->
                    runOnUiThread {
                        if (error != null && !isFinishing) Toast.makeText(this, "Не удалось подключить VPN. Откройте Orbit VPN.", Toast.LENGTH_SHORT).show()
                        finish()
                    }
                }
            }
        }
    }
}
