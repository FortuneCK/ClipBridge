package app.clipbridge

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.drawable.Icon
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper

/**
 * Keeps a connection open to the PC. Whatever the PC copies goes into history
 * and (by default) onto the phone clipboard. The notification shows the latest
 * item and has a "Send clipboard to PC" button.
 */
class SyncService : Service() {
    companion object {
        private const val CHANNEL = "sync"
        private const val NOTIF_ID = 1

        fun start(ctx: Context) {
            ctx.startForegroundService(Intent(ctx, SyncService::class.java))
        }

        fun stop(ctx: Context) {
            ctx.stopService(Intent(ctx, SyncService::class.java))
            Status.set("Receiving from the PC is off")
        }
    }

    @Volatile private var running = false
    private var thread: Thread? = null
    private var lastStatus = ""
    private var lastItem: HItem? = null
    private val main = Handler(Looper.getMainLooper())

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val nm = getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(
            NotificationChannel(CHANNEL, "Clipboard sync", NotificationManager.IMPORTANCE_LOW)
        )
        val n = buildNotification("Connecting to PC…")
        if (Build.VERSION.SDK_INT >= 29) {
            startForeground(NOTIF_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE)
        } else {
            startForeground(NOTIF_ID, n)
        }
        if (thread == null) {
            running = true
            thread = Thread({ loop() }, "clipbridge-sync").also { it.start() }
        }
        return START_STICKY
    }

    override fun onDestroy() {
        running = false
        thread?.interrupt()
        Net.abortPoll()
        super.onDestroy()
    }

    private fun loop() {
        var backoff = 1000L
        var named = false
        while (running) {
            try {
                if (!named) {
                    Net.ping(this)
                    named = true
                }
                status(connectedText())
                val got = Net.poll(this)
                if (!running) break
                if (got != null) apply(got)
                backoff = 1000L
            } catch (e: NotPairedException) {
                if (!running) break
                named = false
                status(e.message ?: "Not paired")
                try {
                    Thread.sleep(30_000)
                } catch (ie: InterruptedException) {
                    break
                }
            } catch (e: Exception) {
                if (!running) break
                named = false
                status("Not connected. ${Net.friendly(e)} Retrying…")
                try {
                    Thread.sleep(backoff)
                } catch (ie: InterruptedException) {
                    break
                }
                backoff = (backoff * 2).coerceAtMost(30_000L)
            }
        }
    }

    private fun connectedText() =
        "Connected to " + Status.pcName.ifEmpty { "PC" } + if (Net.usesBluetooth(this)) " over Bluetooth" else ""

    private fun apply(inc: Incoming) {
        val item = HistoryStore.add(this, "in", inc.mime, inc.bytes, inc.fromName, inc.fromType)
        lastItem = item
        val auto = prefs(this).getBoolean("autoCopy", true)
        if (auto) main.post { item.copyToClipboard(this) }
        lastStatus = "" // force the notification to show the new item
        status(connectedText())
    }

    private fun status(s: String) {
        Status.set(s, s.startsWith("Connected"))
        if (s == lastStatus) return
        lastStatus = s
        getSystemService(NotificationManager::class.java).notify(NOTIF_ID, buildNotification(s))
    }

    private fun thumb(it: HItem): Bitmap? = try {
        val f = HistoryStore.file(this, it)
        val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeFile(f.path, o)
        var sample = 1
        while (o.outWidth / sample > 1024 || o.outHeight / sample > 1024) sample *= 2
        BitmapFactory.decodeFile(f.path, BitmapFactory.Options().apply { inSampleSize = sample })
    } catch (e: Exception) {
        null
    }

    private fun buildNotification(statusText: String): Notification {
        val sendPi = PendingIntent.getActivity(
            this, 1,
            Intent(this, SendActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        val openPi = PendingIntent.getActivity(
            this, 2, Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        val action = Notification.Action.Builder(
            Icon.createWithResource(this, R.drawable.ic_clip), "Send clipboard to PC", sendPi
        ).build()
        val b = Notification.Builder(this, CHANNEL)
            .setSmallIcon(R.drawable.ic_clip)
            .setContentIntent(openPi)
            .addAction(action)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
        val it = lastItem
        if (it == null) {
            b.setContentTitle("ClipBridge").setContentText(statusText)
                .setStyle(Notification.BigTextStyle().bigText(statusText))
        } else {
            val auto = prefs(this).getBoolean("autoCopy", true)
            val from = it.pc ?: "PC"
            val title = if (auto) "From $from, on your clipboard" else "From $from, saved in history"
            b.setContentTitle(title).setSubText(statusText)
            if (it.kind == "image") {
                b.setContentText("Image, ${it.w} by ${it.h}")
                thumb(it)?.let { bmp -> b.setStyle(Notification.BigPictureStyle().bigPicture(bmp)) }
            } else {
                val full = it.text ?: ""
                b.setContentText(it.preview(120))
                    .setStyle(Notification.BigTextStyle().bigText(if (full.length > 1500) full.take(1500) + "…" else full))
            }
        }
        return b.build()
    }
}
