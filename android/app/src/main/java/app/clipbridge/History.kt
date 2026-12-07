package app.clipbridge

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.graphics.BitmapFactory
import android.os.Handler
import android.os.Looper
import android.text.format.DateFormat
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.security.MessageDigest
import java.util.Calendar

/** One thing that went through ClipBridge on this phone. */
class HItem(
    val id: Long,
    var time: Long,
    var dir: String,          // "in" = from PC, "out" = sent to PC
    val kind: String,         // "text" or "image"
    val text: String?,
    val file: String?,
    val mime: String,
    val w: Int,
    val h: Int,
    val size: Int,            // characters for text, bytes for images
    val hash: String,
    var pc: String?,          // the other device's name (sender for "in", hub for "out")
    var type: String? = null, // "pc", "phone" or "tablet" (sender, for "in" items)
) {
    fun toJson(): JSONObject = JSONObject()
        .put("id", id).put("time", time).put("dir", dir).put("kind", kind)
        .put("text", text).put("file", file).put("mime", mime)
        .put("w", w).put("h", h).put("size", size).put("hash", hash).put("pc", pc).put("type", type)

    companion object {
        fun fromJson(o: JSONObject) = HItem(
            o.getLong("id"), o.getLong("time"), o.getString("dir"), o.getString("kind"),
            o.optString("text").takeIf { o.has("text") && !o.isNull("text") },
            o.optString("file").takeIf { o.has("file") && !o.isNull("file") },
            o.optString("mime", "text/plain"), o.optInt("w"), o.optInt("h"),
            o.optInt("size"), o.optString("hash"),
            o.optString("pc").takeIf { o.has("pc") && !o.isNull("pc") },
            o.optString("type").takeIf { o.has("type") && !o.isNull("type") },
        )
    }
}

object HistoryStore {
    private const val LIMIT = 300
    private var loaded = false
    private lateinit var dir: File
    private val items = mutableListOf<HItem>()
    private var nextId = 0L
    private val listeners = mutableSetOf<() -> Unit>()
    private val main = Handler(Looper.getMainLooper())

    fun dir(ctx: Context): File {
        load(ctx)
        return dir
    }

    @Synchronized
    private fun load(ctx: Context) {
        if (loaded) return
        dir = File(ctx.filesDir, "history").apply { mkdirs() }
        val idx = File(dir, "index.json")
        if (idx.isFile) {
            try {
                val arr = JSONArray(idx.readText())
                for (i in 0 until arr.length()) items.add(HItem.fromJson(arr.getJSONObject(i)))
            } catch (e: Exception) {
            }
        }
        nextId = items.maxOfOrNull { it.id } ?: 0
        loaded = true
    }

    @Synchronized
    private fun save() {
        val arr = JSONArray()
        items.forEach { arr.put(it.toJson()) }
        val tmp = File(dir, "index.json.tmp")
        tmp.writeText(arr.toString())
        tmp.renameTo(File(dir, "index.json"))
    }

    private fun changed() = main.post { listeners.toList().forEach { it() } }

    fun listen(l: () -> Unit) = main.post { listeners.add(l) }
    fun unlisten(l: () -> Unit) = main.post { listeners.remove(l) }

    @Synchronized
    fun list(ctx: Context): List<HItem> {
        load(ctx)
        return items.toList()
    }

    /** Records an item; the same content again just moves to the top. */
    fun add(ctx: Context, direction: String, mime: String, bytes: ByteArray, pc: String? = null, type: String? = null): HItem {
        load(ctx)
        val hash = sha(mime.substringBefore(';') + "\u0000", bytes)
        synchronized(this) {
            val old = items.indexOfFirst { it.hash == hash }
            if (old >= 0) {
                val it = items.removeAt(old)
                it.time = System.currentTimeMillis()
                it.dir = direction
                if (pc != null) it.pc = pc
                if (type != null) it.type = type
                items.add(0, it)
                save()
                changed()
                return it
            }
            nextId++
            val item = if (mime.startsWith("image/")) {
                val ext = when (mime.substringBefore(';')) {
                    "image/jpeg" -> "jpg"; "image/gif" -> "gif"; "image/webp" -> "webp"; else -> "png"
                }
                val f = File(dir, "$nextId.$ext")
                f.writeBytes(bytes)
                val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                BitmapFactory.decodeByteArray(bytes, 0, bytes.size, o)
                HItem(nextId, System.currentTimeMillis(), direction, "image", null, f.name,
                    mime.substringBefore(';'), o.outWidth.coerceAtLeast(0), o.outHeight.coerceAtLeast(0),
                    bytes.size, hash, pc, type)
            } else {
                val text = String(bytes, Charsets.UTF_8)
                HItem(nextId, System.currentTimeMillis(), direction, "text", text, null, "text/plain",
                    0, 0, text.codePointCount(0, text.length), hash, pc, type)
            }
            items.add(0, item)
            while (items.size > LIMIT) {
                items.removeAt(items.size - 1).file?.let { File(dir, it).delete() }
            }
            save()
            changed()
            return item
        }
    }

    /** Takes an item out of the list. Its image file stays until [forget], so it can be undone. */
    @Synchronized
    fun remove(ctx: Context, id: Long): HItem? {
        load(ctx)
        val i = items.indexOfFirst { it.id == id }
        if (i < 0) return null
        val it = items.removeAt(i)
        save()
        changed()
        return it
    }

    @Synchronized
    fun restore(ctx: Context, it: HItem) {
        load(ctx)
        if (items.any { x -> x.id == it.id }) return
        val at = items.indexOfFirst { x -> x.time < it.time }.let { i -> if (i < 0) items.size else i }
        items.add(at, it)
        save()
        changed()
    }

    /** Deletes a removed item's file for good (once undo is no longer possible). */
    @Synchronized
    fun forget(ctx: Context, it: HItem) {
        load(ctx)
        if (items.none { x -> x.id == it.id }) it.file?.let { f -> File(dir, f).delete() }
    }

    @Synchronized
    fun clear(ctx: Context) {
        load(ctx)
        items.forEach { it.file?.let { f -> File(dir, f).delete() } }
        items.clear()
        save()
        changed()
    }

    fun file(ctx: Context, it: HItem): File = File(dir(ctx), it.file ?: "")

    private fun sha(prefix: String, b: ByteArray): String {
        val md = MessageDigest.getInstance("SHA-256")
        md.update(prefix.toByteArray())
        md.update(b)
        return md.digest().take(16).joinToString("") { "%02x".format(it) }
    }
}

/** Connection status shown on the main screen and in the notification. */
object Status {
    @Volatile var text: String = ""
        private set
    @Volatile var pcName: String = ""
    @Volatile var connected: Boolean = false
        private set
    private val listeners = mutableSetOf<() -> Unit>()
    private val main = Handler(Looper.getMainLooper())

    fun set(s: String, isConnected: Boolean = false) {
        text = s
        connected = isConnected
        main.post { listeners.toList().forEach { it() } }
    }

    fun listen(l: () -> Unit) = main.post { listeners.add(l) }
    fun unlisten(l: () -> Unit) = main.post { listeners.remove(l) }
}

fun HItem.payload(ctx: Context): Payload =
    if (kind == "text") textPayload(text ?: "")
    else imagePayload(mime, HistoryStore.file(ctx, this).readBytes())

/** Puts a history item on the phone clipboard. */
fun HItem.copyToClipboard(ctx: Context) {
    val cm = ctx.getSystemService(ClipboardManager::class.java)
    val clip = if (kind == "text") {
        ClipData.newPlainText("ClipBridge", text ?: "")
    } else {
        ClipData.newUri(ctx.contentResolver, "Image", ImageProvider.uriFor(ctx, HistoryStore.file(ctx, this)))
    }
    cm.setPrimaryClip(clip)
}

fun HItem.preview(max: Int = 80): String {
    if (kind == "image") return if (w > 0) "image, $w by $h" else "image"
    val t = (text ?: "").trim().replace(Regex("\\s+"), " ")
    return if (t.length > max) t.take(max) + "…" else t
}

fun whenText(ctx: Context, t: Long): String {
    val time = DateFormat.getTimeFormat(ctx).format(t)
    val now = Calendar.getInstance()
    val c = Calendar.getInstance().apply { timeInMillis = t }
    val sameYear = now.get(Calendar.YEAR) == c.get(Calendar.YEAR)
    val dayDiff = now.get(Calendar.DAY_OF_YEAR) - c.get(Calendar.DAY_OF_YEAR)
    return when {
        sameYear && dayDiff == 0 -> "today $time"
        sameYear && dayDiff == 1 -> "yesterday $time"
        else -> DateFormat.format("d MMM", c).toString() + " " + time
    }
}
