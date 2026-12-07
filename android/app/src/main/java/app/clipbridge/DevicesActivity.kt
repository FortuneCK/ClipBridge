package app.clipbridge

import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Color
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.LayoutInflater
import android.view.MenuItem
import android.view.View
import android.widget.Button
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.ViewCompat
import com.google.android.material.color.MaterialColors
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import com.google.android.material.snackbar.Snackbar
import com.google.zxing.BarcodeFormat
import com.google.zxing.EncodeHintType
import com.google.zxing.qrcode.QRCodeWriter

/** Every device syncing through the hub PC, with add and remove. */
class DevicesActivity : AppCompatActivity() {
    private lateinit var intro: TextView
    private lateinit var list: LinearLayout
    private lateinit var qr: ImageView
    private val main = Handler(Looper.getMainLooper())
    private var lastLink = ""
    private val tick = object : Runnable {
        override fun run() {
            load()
            main.postDelayed(this, 15_000)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_devices)
        title = "Devices"
        supportActionBar?.setDisplayHomeAsUpEnabled(true)
        intro = findViewById(R.id.intro)
        list = findViewById(R.id.devList)
        qr = findViewById(R.id.qr)
        findViewById<Button>(R.id.disconnect).setOnClickListener { disconnect() }
    }

    override fun onResume() {
        super.onResume()
        main.post(tick)
    }

    override fun onPause() {
        main.removeCallbacks(tick)
        super.onPause()
    }

    override fun onOptionsItemSelected(item: MenuItem): Boolean {
        if (item.itemId == android.R.id.home) {
            finish(); return true
        }
        return super.onOptionsItemSelected(item)
    }

    private fun snack(s: String) = Snackbar.make(findViewById(R.id.root), s, Snackbar.LENGTH_LONG).show()

    private fun load() {
        Thread {
            val r = try {
                Result.success(Net.devices(this))
            } catch (e: Exception) {
                Result.failure(e)
            }
            runOnUiThread {
                if (isFinishing) return@runOnUiThread
                r.onSuccess { show(it) }.onFailure { e ->
                    intro.text = if (e is NotPairedException) e.message
                    else "Couldn't load the device list: ${Net.friendly(e)}"
                    if (e is NotPairedException) {
                        list.removeAllViews()
                        findViewById<View>(R.id.addCard).visibility = View.GONE
                    }
                }
            }
        }.start()
    }

    private fun show(info: DevicesInfo) {
        val others = info.devices.count { !it.you && !it.hub }
        intro.text = "Everything copied on one of these is sent to all the others. They all sync through ${info.hubName}" +
            if (others == 0) ", and this is the only device so far." else "."
        findViewById<View>(R.id.addCard).visibility = View.VISIBLE
        val focusedId = (currentFocus?.tag as? String)
        list.removeAllViews()
        val inf = LayoutInflater.from(this)
        for (d in info.devices) {
            val v = inf.inflate(R.layout.item_device, list, false)
            val kind = typeName(d.type)
            v.findViewById<ImageView>(R.id.icon).setImageResource(typeIcon(d.type))
            v.findViewById<TextView>(R.id.name).text = d.name
            val badge = v.findViewById<TextView>(R.id.badge)
            when {
                d.you -> { badge.text = "This ${kind.lowercase()}"; badge.visibility = View.VISIBLE }
                d.hub -> { badge.text = "Hub"; badge.visibility = View.VISIBLE }
            }
            val seen = if (d.lastSeen > 0) "last seen " + whenText(this, d.lastSeen) else "not seen yet"
            val sub = when {
                d.hub -> "$kind · everything syncs through here"
                d.you -> "$kind · this device"
                d.online -> "$kind · online" + when (d.via) {
                    "bluetooth" -> " via Bluetooth"
                    "wifi" -> " via Wi-Fi"
                    else -> ""
                }
                else -> "$kind · $seen"
            }
            v.findViewById<TextView>(R.id.sub).text = sub
            val dot = v.findViewById<ImageView>(R.id.online)
            dot.setColorFilter(if (d.online || d.you) Color.parseColor("#2FA66A") else
                MaterialColors.getColor(v, com.google.android.material.R.attr.colorOutline))
            val row = v.findViewById<View>(R.id.row)
            row.contentDescription = "${d.name}, $kind" + (if (d.hub) ", hub" else "") +
                (if (d.you) ", this device" else "") + ", " + (if (d.online || d.you || d.hub) "online" else seen)
            row.isFocusable = true
            ViewCompat.setAccessibilityHeading(row, false)
            val remove = v.findViewById<Button>(R.id.remove)
            if (d.hub || d.you) {
                remove.visibility = View.GONE
            } else {
                remove.contentDescription = "Remove ${d.name}"
                remove.tag = d.id
                remove.setOnClickListener { confirmRemove(d) }
            }
            list.addView(v)
        }
        focusedId?.let { id -> list.findViewWithTag<View>(id)?.requestFocus() }
        findViewById<TextView>(R.id.pcHelp).text =
            "Another PC: on that PC, open ClipBridge, go to Devices, choose Join another PC and pick ${info.hubName}. It asks for the pairing code shown in ClipBridge on ${info.hubName}."
        if (info.link.isNotEmpty() && info.link != lastLink) {
            lastLink = info.link
            qr.setImageBitmap(qrBitmap(info.link, 600))
            qr.contentDescription = "Pairing QR code for ${info.hubName}"
        }
    }

    private fun confirmRemove(d: Dev) {
        MaterialAlertDialogBuilder(this)
            .setTitle("Remove ${d.name}?")
            .setMessage("It stops syncing straight away, and needs to be paired again to come back.")
            .setPositiveButton("Remove") { _, _ ->
                Thread {
                    val msg = try {
                        Net.removeDevice(this, d.id)
                        "${d.name} removed"
                    } catch (e: Exception) {
                        "Couldn't remove: ${Net.friendly(e)}"
                    }
                    runOnUiThread { snack(msg); load() }
                }.start()
            }
            .setNegativeButton("Cancel", null)
            .show()
    }

    private fun disconnect() {
        val hub = prefs(this).getString("hubName", null) ?: "the PC"
        MaterialAlertDialogBuilder(this)
            .setTitle("Disconnect this device?")
            .setMessage("It stops syncing with $hub and your other devices. Your history on this device stays. You can pair again any time by scanning the QR code.")
            .setPositiveButton("Disconnect") { _, _ ->
                Thread {
                    Net.unpair(this)
                    prefs(this).edit().putBoolean("receive", false).apply()
                    runOnUiThread {
                        SyncService.stop(this)
                        Status.set("Not connected to a PC yet")
                        startActivity(Intent(this, SettingsActivity::class.java))
                        finish()
                    }
                }.start()
            }
            .setNegativeButton("Cancel", null)
            .show()
    }
}

fun qrBitmap(text: String, size: Int): Bitmap {
    val m = QRCodeWriter().encode(text, BarcodeFormat.QR_CODE, size, size, mapOf(EncodeHintType.MARGIN to 1))
    val px = IntArray(size * size)
    for (y in 0 until size) for (x in 0 until size) px[y * size + x] = if (m[x, y]) Color.BLACK else Color.WHITE
    return Bitmap.createBitmap(px, size, size, Bitmap.Config.ARGB_8888)
}
