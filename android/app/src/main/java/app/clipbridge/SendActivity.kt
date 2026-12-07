package app.clipbridge

import android.app.Activity
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.widget.Toast

/**
 * Invisible screen. Android only lets the app in focus read the clipboard,
 * so the tile and notification button open this for a moment: it grabs the
 * clipboard, sends it to the PC, says what happened, and closes.
 * It is also the "Send to PC" entry in the share menu.
 */
class SendActivity : Activity() {
    private var started = false
    private val handler = Handler(Looper.getMainLooper())

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (intent?.action == Intent.ACTION_SEND) {
            started = true
            handleShare(intent)
        } else {
            // Normally onWindowFocusChanged fires first; this is a fallback.
            handler.postDelayed({ fromClipboard() }, 1500)
        }
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus) fromClipboard()
    }

    private fun fromClipboard() {
        if (started) return
        started = true
        val p = try {
            readClipboard(this)
        } catch (e: Exception) {
            done("Couldn't read the clipboard: ${Net.friendly(e)}")
            return
        }
        if (p == null) {
            done("Clipboard is empty")
            return
        }
        send(p)
    }

    private fun handleShare(i: Intent) {
        val text = i.getStringExtra(Intent.EXTRA_TEXT)
        val uri: Uri? = if (Build.VERSION.SDK_INT >= 33) {
            i.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java)
        } else {
            @Suppress("DEPRECATION")
            i.getParcelableExtra<Uri>(Intent.EXTRA_STREAM)
        }
        Thread {
            try {
                val p = when {
                    uri != null -> {
                        val type = contentResolver.getType(uri) ?: i.type ?: "image/png"
                        val raw = contentResolver.openInputStream(uri)?.use { it.readBytes() }
                            ?: throw java.io.IOException("Couldn't open the shared item")
                        imagePayload(type, raw)
                    }
                    !text.isNullOrEmpty() -> textPayload(text)
                    else -> null
                }
                if (p == null) runOnUiThread { done("Nothing to send") } else sendBlocking(p)
            } catch (e: Exception) {
                runOnUiThread { done("Not sent: ${Net.friendly(e)}") }
            }
        }.start()
    }

    private fun send(p: Payload) {
        Thread { sendBlocking(p) }.start()
    }

    private fun sendBlocking(p: Payload) {
        val msg = try {
            Net.send(this, p)
            val it = HistoryStore.add(this, "out", p.mime, p.bytes, prefs(this).getString("hubName", null) ?: Status.pcName.ifEmpty { null })
            "Sent to your devices: ${it.preview(60)}"
        } catch (e: Exception) {
            "Not sent: ${Net.friendly(e)}"
        }
        runOnUiThread { done(msg) }
    }

    private fun done(msg: String) {
        handler.removeCallbacksAndMessages(null)
        Toast.makeText(applicationContext, msg, Toast.LENGTH_LONG).show()
        finish()
    }
}
