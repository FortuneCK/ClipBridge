package app.clipbridge

import android.content.ClipboardManager
import android.content.Context
import android.content.SharedPreferences
import android.graphics.BitmapFactory
import android.graphics.Bitmap
import android.net.ConnectivityManager
import android.os.Build
import org.json.JSONObject
import java.net.URLDecoder
import java.text.SimpleDateFormat
import java.util.Locale
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.Inet4Address
import java.net.InetAddress
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.net.ConnectException
import java.net.HttpURLConnection
import java.net.NoRouteToHostException
import java.net.SocketTimeoutException
import java.net.URL
import java.net.UnknownHostException

const val MAX_BYTES = 25 * 1024 * 1024

class Payload(val mime: String, val bytes: ByteArray, val label: String)

class Incoming(val mime: String, val bytes: ByteArray, val id: Long, val fromName: String, val fromType: String)

/** The PC no longer accepts this device (it was removed, or never paired). */
class NotPairedException(msg: String) : IOException(msg)

class Dev(val id: String, val name: String, val type: String, val online: Boolean,
          val lastSeen: Long, val hub: Boolean, val you: Boolean, val via: String = "")

class DevicesInfo(val hubId: String, val hubName: String, val you: String, val devices: List<Dev>, val link: String)

fun prefs(ctx: Context): SharedPreferences =
    ctx.getSharedPreferences("clipbridge", Context.MODE_PRIVATE)

object Net {
    /** One response, from either Wi-Fi (HTTP) or the Bluetooth link. Header names are lower-case. */
    class Resp(val status: Int, val headers: Map<String, String>, val body: ByteArray) {
        fun header(name: String) = headers[name.lowercase()]
        fun text() = String(body, Charsets.UTF_8)
    }

    fun usesBluetooth(ctx: Context) = prefs(ctx).getString("transport", "wifi") == "bluetooth"

    private fun hostPort(ctx: Context): Pair<String, Int> {
        val p = prefs(ctx)
        val host = (p.getString("host", "") ?: "").trim()
            .removePrefix("http://").removePrefix("https://").trimEnd('/')
            .substringBefore(' ') // allow pasting "192.168.1.5 (Wi-Fi)"
        if (host.isEmpty()) throw IOException("Connect to a PC in Settings first")
        val port = p.getString("port", "8765")?.trim()?.toIntOrNull() ?: 8765
        return host to port
    }

    fun isPaired(ctx: Context) = !prefs(ctx).getString("token", "").isNullOrEmpty()

    @Volatile private var pollConn: HttpURLConnection? = null

    /** Stops a waiting poll (used when the background service stops). */
    fun abortPoll() {
        Thread { pollConn?.disconnect() }.start()
        BtLink.close()
    }

    /** Makes a request over the chosen connection; [baseUrl] forces Wi-Fi to that address. */
    private fun call(
        ctx: Context, method: String, path: String, body: ByteArray? = null,
        headers: Map<String, String> = emptyMap(), timeoutMs: Int = 15000,
        baseUrl: String? = null, isPoll: Boolean = false, auth: Boolean = true,
    ): Resp {
        val h = headers.toMutableMap()
        if (auth) prefs(ctx).getString("token", "")?.takeIf { it.isNotEmpty() }?.let { h["X-Token"] = it }
        if (baseUrl == null && usesBluetooth(ctx)) {
            return BtLink.request(ctx, method, path, h, body ?: ByteArray(0), timeoutMs)
        }
        val base = baseUrl ?: hostPort(ctx).let { (host, port) -> "http://$host:$port" }
        val c = URL(base + path).openConnection() as HttpURLConnection
        if (isPoll) pollConn = c
        try {
            c.requestMethod = method
            c.connectTimeout = 5000
            c.readTimeout = timeoutMs
            c.useCaches = false
            h.forEach { (k, v) -> c.setRequestProperty(k, v) }
            if (body != null) {
                c.doOutput = true
                c.setFixedLengthStreamingMode(body.size)
                c.outputStream.use { it.write(body) }
            }
            val status = c.responseCode
            val hdrs = c.headerFields.filterKeys { it != null }.mapKeys { it.key.lowercase() }
                .mapValues { it.value.firstOrNull() ?: "" }
            val stream = if (status >= 400) c.errorStream else c.inputStream
            val bytes = stream?.use { it.readBytes() } ?: ByteArray(0)
            return Resp(status, hdrs, bytes)
        } finally {
            if (isPoll) pollConn = null
            c.disconnect()
        }
    }

    fun deviceName(): String {
        val maker = Build.MANUFACTURER.replaceFirstChar { it.uppercase() }
        val model = Build.MODEL
        return if (model.startsWith(maker, ignoreCase = true)) model else "$maker $model"
    }

    fun deviceType(ctx: Context) =
        if (ctx.resources.configuration.smallestScreenWidthDp >= 600) "tablet" else "phone"

    class Found(val ip: String, val name: String, val port: Int)

    /** Asks the local network "is there a ClipBridge PC here?" and collects replies. */
    fun discover(ctx: Context, port: Int, waitMs: Int = 1800): List<Found> {
        val targets = mutableSetOf<InetAddress>(InetAddress.getByName("255.255.255.255"))
        try {
            val cm = ctx.getSystemService(ConnectivityManager::class.java)
            cm.getLinkProperties(cm.activeNetwork)?.linkAddresses?.forEach { la ->
                val a = la.address
                if (a is Inet4Address) {
                    val ip = a.address
                    val bits = la.prefixLength
                    val v = ((ip[0].toInt() and 255) shl 24) or ((ip[1].toInt() and 255) shl 16) or
                        ((ip[2].toInt() and 255) shl 8) or (ip[3].toInt() and 255)
                    val mask = if (bits == 0) 0 else (-1 shl (32 - bits))
                    val b = v or mask.inv()
                    targets.add(InetAddress.getByAddress(byteArrayOf(
                        (b ushr 24).toByte(), (b ushr 16).toByte(), (b ushr 8).toByte(), b.toByte())))
                }
            }
        } catch (e: Exception) {
        }
        val found = linkedMapOf<String, Found>()
        DatagramSocket().use { s ->
            s.broadcast = true
            s.soTimeout = 300
            val msg = "CLIPBRIDGE?".toByteArray()
            repeat(2) {
                for (t in targets) {
                    try {
                        s.send(DatagramPacket(msg, msg.size, t, port))
                    } catch (e: Exception) {
                    }
                }
            }
            val end = System.currentTimeMillis() + waitMs
            val buf = ByteArray(1024)
            while (System.currentTimeMillis() < end) {
                val p = DatagramPacket(buf, buf.size)
                try {
                    s.receive(p)
                } catch (e: java.net.SocketTimeoutException) {
                    continue
                }
                try {
                    val o = JSONObject(String(p.data, 0, p.length))
                    if (o.optString("app") == "clipbridge" && o.optString("role") != "joined") {
                        val ip = p.address.hostAddress ?: continue
                        found[ip] = Found(ip, o.optString("name", ip), o.optInt("port", port))
                    }
                } catch (e: Exception) {
                }
            }
        }
        return found.values.toList()
    }

    /**
     * Forgets everything about the PC: its key, pairing code, name and the chosen Bluetooth PC.
     * Used when unpairing, and when the PC no longer accepts this device (so it can't silently re-pair).
     */
    fun forgetAll(ctx: Context) {
        prefs(ctx).edit()
            .remove("token").remove("code").remove("deviceId").remove("hubId").remove("hubName")
            .remove("btAddress").remove("btName").remove("session").remove("lastId")
            .apply()
        BtLink.close()
        Status.pcName = ""
        Status.set("Not connected to a PC yet")
    }

    /** Disconnects this device: asks the PC to forget it (if reachable), then forgets the PC. */
    fun unpair(ctx: Context) {
        val id = prefs(ctx).getString("deviceId", "") ?: ""
        try {
            if (id.isNotEmpty() && isPaired(ctx)) {
                call(ctx, "POST", "/devices/" + java.net.URLEncoder.encode(id, "UTF-8") + "/remove", ByteArray(0), timeoutMs = 8000)
            }
        } catch (e: Exception) {
        }
        forgetAll(ctx)
    }

    private fun check(ctx: Context, r: Resp): Resp {
        if (r.status == 401) {
            if (isPaired(ctx)) forgetAll(ctx)
            val hub = prefs(ctx).getString("hubName", null) ?: "the PC"
            throw NotPairedException("This device isn't paired with $hub any more. Scan its QR code again in Settings.")
        }
        if (r.status >= 400) {
            val msg = r.text().trim()
            throw IOException(msg.ifEmpty { "error ${r.status}" }.replaceFirstChar { it.uppercase() })
        }
        return r
    }

    /** Asks an address whether a ClipBridge PC answers there (Wi-Fi only). Returns its ID and name, or null. */
    fun hello(host: String, port: Int): Pair<String, String>? = try {
        val c = URL("http://$host:$port/hello").openConnection() as HttpURLConnection
        c.connectTimeout = 3000
        c.readTimeout = 3000
        try {
            if (c.responseCode != 200) null else {
                val o = JSONObject(c.inputStream.bufferedReader().readText())
                if (o.optString("app") != "clipbridge") null
                else if (o.optString("role") == "joined") throw IOException("joined")
                else o.optString("id") to o.optString("name")
            }
        } finally {
            c.disconnect()
        }
    } catch (e: IOException) {
        if (e.message == "joined") throw e
        null
    }

    /**
     * Pairs with the PC and saves the result. With [host] set it pairs over Wi-Fi at that
     * address; with null it uses the chosen connection (e.g. Bluetooth). With a blank [code]
     * the PC asks its user to allow this device, so this can wait up to two minutes.
     */
    fun pair(ctx: Context, host: String?, port: Int, code: String): String {
        val body = JSONObject().put("name", deviceName()).put("type", deviceType(ctx)).toString().toByteArray()
        val headers = mutableMapOf("Content-Type" to "application/json")
        if (code.isNotBlank()) headers["X-Code"] = code.trim()
        val r = call(ctx, "POST", "/pair", body, headers,
            if (code.isBlank()) 135_000 else 15_000, baseUrl = host?.let { "http://$it:$port" }, auth = isPaired(ctx))
        when (r.status) {
            401 -> throw IOException("Wrong pairing code")
            403 -> throw IOException("The PC said no.")
            408 -> throw IOException("Nobody allowed it on the PC in time. Try again, then choose Allow in ClipBridge on the PC.")
        }
        if (r.status >= 400) throw IOException(r.text().trim().ifEmpty { "error ${r.status}" }.replaceFirstChar { it.uppercase() })
        val o = JSONObject(r.text())
        val e = prefs(ctx).edit()
        if (host != null) e.putString("host", host).putString("port", port.toString())
        if (code.isNotBlank()) e.putString("code", code.trim()) else e.remove("code")
        e.putString("token", o.getString("token")).putString("deviceId", o.getString("id"))
            .putString("hubId", o.optString("hubId")).putString("hubName", o.optString("hubName"))
            .remove("session").remove("lastId")
            .apply()
        Status.pcName = o.optString("hubName")
        return o.optString("hubName")
    }

    /** Version 0.4 and older saved only the pairing code: trade it for a token once. */
    fun ensurePaired(ctx: Context) {
        if (isPaired(ctx)) return
        val code = prefs(ctx).getString("code", "") ?: ""
        if (code.isEmpty()) throw NotPairedException("Not connected to a PC yet. Scan its QR code in Settings.")
        if (usesBluetooth(ctx)) pair(ctx, null, 0, code)
        else hostPort(ctx).let { (h, p) -> pair(ctx, h, p, code) }
    }

    fun ping(ctx: Context): String {
        ensurePaired(ctx)
        val name = check(ctx, call(ctx, "GET", "/ping", timeoutMs = 8000)).text()
        Status.pcName = name
        prefs(ctx).edit().putString("hubName", name).apply()
        return name
    }

    fun send(ctx: Context, p: Payload) {
        if (p.bytes.size > MAX_BYTES) throw IOException("Too large to send (over 25 MB)")
        ensurePaired(ctx)
        check(ctx, call(ctx, "POST", "/clip", p.bytes, mapOf("Content-Type" to p.mime), 60000))
    }

    /** Waits up to ~25 s for something new from the other devices. Null means nothing new. */
    fun poll(ctx: Context): Incoming? {
        ensurePaired(ctx)
        val p = prefs(ctx)
        val after = p.getLong("lastId", 0)
        val session = p.getString("session", "") ?: ""
        val r = check(ctx, call(ctx, "GET", "/next?after=$after&session=$session", timeoutMs = 45000, isPoll = true))
        val id = r.header("X-Clip-Id")?.toLongOrNull() ?: after
        p.edit().putString("session", r.header("X-Session") ?: "").putLong("lastId", id).apply()
        if (r.status == 204) return null
        val mime = (r.header("Content-Type") ?: "text/plain").substringBefore(';').trim()
        val from = URLDecoder.decode(r.header("X-From-Name") ?: "", "UTF-8").ifEmpty { Status.pcName.ifEmpty { "PC" } }
        return Incoming(mime, r.body, id, from, r.header("X-From-Type") ?: "pc")
    }

    private fun parseTime(s: String): Long = try {
        SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss", Locale.US).apply { timeZone = java.util.TimeZone.getTimeZone("UTC") }
            .parse(s.take(19))?.time ?: 0L
    } catch (e: Exception) {
        0L
    }

    fun devices(ctx: Context): DevicesInfo {
        ensurePaired(ctx)
        val o = JSONObject(check(ctx, call(ctx, "GET", "/devices", timeoutMs = 10000)).text())
        val arr = o.getJSONArray("devices")
        val list = (0 until arr.length()).map { i ->
            val d = arr.getJSONObject(i)
            Dev(d.getString("id"), d.getString("name"), d.optString("type", "phone"),
                d.optBoolean("online"), parseTime(d.optString("lastSeen")), d.optBoolean("hub"), d.optBoolean("you"),
                d.optString("via"))
        }
        return DevicesInfo(o.optString("hubId"), o.optString("hubName"), o.optString("you"), list, o.optString("link"))
    }

    fun removeDevice(ctx: Context, id: String) {
        check(ctx, call(ctx, "POST", "/devices/" + java.net.URLEncoder.encode(id, "UTF-8") + "/remove", ByteArray(0), timeoutMs = 10000))
        if (id == prefs(ctx).getString("deviceId", "")) forgetAll(ctx)
    }

    fun friendly(e: Throwable): String = when (e) {
        is BtLink.BtException -> e.message ?: "Bluetooth problem"
        is ConnectException, is NoRouteToHostException, is SocketTimeoutException ->
            "Can't reach the PC. Is ClipBridge running there, and are both on the same Wi-Fi?"
        is UnknownHostException -> "PC address not found. Check the address."
        else -> e.message ?: e.javaClass.simpleName
    }
}

/** Reads the phone clipboard. Only works while one of our screens has focus. */
fun readClipboard(ctx: Context): Payload? {
    val cm = ctx.getSystemService(ClipboardManager::class.java) ?: return null
    val clip = cm.primaryClip ?: return null
    if (clip.itemCount == 0) return null
    val item = clip.getItemAt(0)
    val uri = item.uri
    if (uri != null) {
        val type = ctx.contentResolver.getType(uri)
            ?: clip.description.takeIf { it.mimeTypeCount > 0 }?.getMimeType(0) ?: ""
        if (type.startsWith("image/")) {
            val raw = ctx.contentResolver.openInputStream(uri)?.use { it.readBytes() } ?: return null
            return imagePayload(type, raw)
        }
    }
    val text = item.text ?: item.coerceToText(ctx)
    if (text.isNullOrEmpty()) return null
    return textPayload(text.toString())
}

fun textPayload(text: String): Payload {
    val n = text.codePointCount(0, text.length)
    return Payload("text/plain; charset=utf-8", text.toByteArray(Charsets.UTF_8),
        "text ($n characters)")
}

fun imagePayload(type: String, raw: ByteArray): Payload {
    if (raw.size > MAX_BYTES) throw IOException("Image is too large (over 25 MB)")
    // The PC understands PNG, JPEG and GIF; turn anything else (WebP, HEIC) into PNG.
    if (type == "image/png" || type == "image/jpeg" || type == "image/gif") {
        return Payload(type, raw, "image")
    }
    val bmp = BitmapFactory.decodeByteArray(raw, 0, raw.size)
        ?: throw IOException("Can't read this image type ($type)")
    val out = ByteArrayOutputStream()
    bmp.compress(Bitmap.CompressFormat.PNG, 100, out)
    return Payload("image/png", out.toByteArray(), "image")
}
