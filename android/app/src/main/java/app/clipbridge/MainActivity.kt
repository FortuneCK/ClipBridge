package app.clipbridge

import android.content.ClipData
import android.content.ComponentName
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.os.Bundle
import android.text.Editable
import android.text.TextWatcher
import android.util.LruCache
import android.view.LayoutInflater
import android.view.Menu
import android.view.MenuItem
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.recyclerview.widget.LinearLayoutManager
import androidx.recyclerview.widget.RecyclerView
import com.google.android.material.card.MaterialCardView
import com.google.android.material.chip.ChipGroup
import com.google.android.material.color.MaterialColors
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import com.google.android.material.floatingactionbutton.ExtendedFloatingActionButton
import com.google.android.material.snackbar.Snackbar
import java.util.concurrent.Executors

/** Main screen: connection status, history and the Send clipboard button. */
class MainActivity : AppCompatActivity() {
    private lateinit var statusText: TextView
    private lateinit var statusDot: ImageView
    private lateinit var statusAction: Button
    private lateinit var statusCard: MaterialCardView
    private lateinit var search: TextView
    private lateinit var filters: ChipGroup
    private lateinit var list: RecyclerView
    private lateinit var empty: LinearLayout
    private lateinit var fab: ExtendedFloatingActionButton

    private val adapter = HistoryAdapter()
    private var all: List<HItem> = emptyList()
    private var shown: List<HItem> = emptyList()
    private val expanded = mutableSetOf<Long>()
    private val loader = Executors.newFixedThreadPool(2)
    private val thumbs = object : LruCache<Long, Bitmap>(24 * 1024 * 1024) {
        override fun sizeOf(key: Long, value: Bitmap) = value.byteCount
    }
    private val onHistory: () -> Unit = { reload() }
    private val onStatus: () -> Unit = { showStatus() }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)
        statusText = findViewById(R.id.statusText)
        statusDot = findViewById(R.id.statusDot)
        statusAction = findViewById(R.id.statusAction)
        statusCard = findViewById(R.id.statusCard)
        search = findViewById(R.id.search)
        filters = findViewById(R.id.filters)
        list = findViewById(R.id.list)
        empty = findViewById(R.id.empty)
        fab = findViewById(R.id.fab)

        list.layoutManager = LinearLayoutManager(this)
        list.adapter = adapter
        list.addOnScrollListener(object : RecyclerView.OnScrollListener() {
            override fun onScrolled(rv: RecyclerView, dx: Int, dy: Int) {
                if (dy > 12 && fab.isExtended) fab.shrink()
                if (dy < -12 && !fab.isExtended) fab.extend()
            }
        })
        search.addTextChangedListener(object : TextWatcher {
            override fun beforeTextChanged(s: CharSequence?, a: Int, b: Int, c: Int) {}
            override fun onTextChanged(s: CharSequence?, a: Int, b: Int, c: Int) {}
            override fun afterTextChanged(s: Editable?) = filter()
        })
        filters.setOnCheckedStateChangeListener { _, _ -> filter() }
        fab.setOnClickListener { sendClipboard() }
        statusAction.setOnClickListener { startActivity(Intent(this, SettingsActivity::class.java)) }

        if (savedInstanceState == null) {
            val unpaired = (prefs(this).getString("host", "") ?: "").isEmpty()
            when {
                // Someone updating from an older version is already set up.
                !TutorialActivity.seen(this) && !unpaired -> TutorialActivity.markSeen(this)
                // Very first launch: the tutorial, which then leads into pairing.
                !TutorialActivity.seen(this) -> TutorialActivity.open(this, firstRun = true)
                unpaired -> startActivity(Intent(this, SettingsActivity::class.java))
            }
        }
    }

    override fun onResume() {
        super.onResume()
        HistoryStore.listen(onHistory)
        Status.listen(onStatus)
        reload()
        showStatus()
        if (prefs(this).getBoolean("receive", false)) SyncService.start(this)
    }

    override fun onPause() {
        HistoryStore.unlisten(onHistory)
        Status.unlisten(onStatus)
        super.onPause()
    }

    override fun onDestroy() {
        loader.shutdownNow()
        super.onDestroy()
    }

    override fun onCreateOptionsMenu(menu: Menu): Boolean {
        menu.add(0, 3, 0, "Devices").setIcon(R.drawable.ic_devices)
            .setShowAsAction(MenuItem.SHOW_AS_ACTION_ALWAYS)
        menu.add(0, 1, 0, "Settings").setIcon(R.drawable.ic_settings)
            .setShowAsAction(MenuItem.SHOW_AS_ACTION_ALWAYS)
        menu.add(0, 4, 1, "How to use ClipBridge").setShowAsAction(MenuItem.SHOW_AS_ACTION_NEVER)
        menu.add(0, 2, 2, "Clear history").setShowAsAction(MenuItem.SHOW_AS_ACTION_NEVER)
        return true
    }

    override fun onOptionsItemSelected(item: MenuItem): Boolean {
        when (item.itemId) {
            1 -> startActivity(Intent(this, SettingsActivity::class.java))
            4 -> TutorialActivity.open(this)
            3 -> startActivity(Intent(this, if (Net.isPaired(this)) DevicesActivity::class.java else SettingsActivity::class.java))
            2 -> MaterialAlertDialogBuilder(this)
                .setTitle("Clear history?")
                .setMessage("This deletes everything in the history on this phone. The PC's history isn't touched.")
                .setPositiveButton("Clear") { _, _ -> HistoryStore.clear(this); snack("History cleared") }
                .setNegativeButton("Cancel", null)
                .show()
            else -> return super.onOptionsItemSelected(item)
        }
        return true
    }

    private fun color(attr: Int) = MaterialColors.getColor(statusCard, attr)

    private fun showStatus() {
        val p = prefs(this)
        val setUp = Net.isPaired(this) || (p.getString("code", "") ?: "").isNotEmpty()
        val receiving = p.getBoolean("receive", false)
        val (text, state) = when {
            !setUp -> (if (Status.text.isNotEmpty() && !Status.connected) Status.text else "Not connected to a PC yet") to 0
            !receiving -> "Sending is ready. Getting copies from your other devices is off." to 1
            Status.connected -> Status.text to 2
            Status.text.isNotEmpty() -> Status.text to 0
            else -> "Connecting…" to 1
        }
        statusText.text = text
        statusDot.setColorFilter(when (state) {
            2 -> color(com.google.android.material.R.attr.colorPrimary)
            1 -> color(com.google.android.material.R.attr.colorTertiary)
            else -> color(com.google.android.material.R.attr.colorError)
        })
        statusAction.visibility = if (!setUp) View.VISIBLE else View.GONE
        statusAction.text = "Connect"
    }

    private fun reload() {
        all = HistoryStore.list(this)
        filter()
    }

    private fun filter() {
        val q = search.text.toString().trim().lowercase()
        val f = filters.checkedChipId
        shown = all.filter {
            val okFilter = when (f) {
                R.id.fIn -> it.dir == "in"
                R.id.fOut -> it.dir == "out"
                R.id.fText -> it.kind == "text"
                R.id.fImage -> it.kind == "image"
                else -> true
            }
            okFilter && (q.isEmpty() ||
                (if (it.kind == "text") (it.text ?: "").lowercase().contains(q) else "image picture".contains(q)))
        }
        adapter.notifyDataSetChanged()
        val none = shown.isEmpty()
        empty.visibility = if (none) View.VISIBLE else View.GONE
        findViewById<TextView>(R.id.emptyTitle).text =
            if (all.isEmpty()) "Nothing here yet" else "No matches"
        findViewById<TextView>(R.id.emptyText).text =
            if (all.isEmpty()) "Copy something on your PC or another device, or send something from this phone. Everything sent either way shows up here to copy again any time."
            else "Try a different search or filter."
    }

    private fun snack(s: String, long: Boolean = false): Snackbar =
        Snackbar.make(findViewById(R.id.root), s, if (long) Snackbar.LENGTH_LONG else Snackbar.LENGTH_SHORT)
            .setAnchorView(fab).also { it.show() }

    private fun sendClipboard() {
        val p = try {
            readClipboard(this)
        } catch (e: Exception) {
            snack("Couldn't read the clipboard: ${Net.friendly(e)}", true); return
        }
        if (p == null) {
            snack("Clipboard is empty"); return
        }
        sendPayload(p)
    }

    private fun sendPayload(p: Payload) {
        Thread {
            val msg = try {
                Net.send(this, p)
                val it = HistoryStore.add(this, "out", p.mime, p.bytes, prefs(this).getString("hubName", null) ?: Status.pcName.ifEmpty { null })
                "Sent to your devices: ${it.preview(60)}"
            } catch (e: Exception) {
                "Not sent: ${Net.friendly(e)}"
            }
            runOnUiThread { snack(msg, true) }
        }.start()
    }

    private fun delete(it: HItem) {
        val removed = HistoryStore.remove(this, it.id) ?: return
        val bar = snack("Deleted", true)
        bar.setAction("Undo") { HistoryStore.restore(this, removed) }
        bar.addCallback(object : Snackbar.Callback() {
            override fun onDismissed(sb: Snackbar?, event: Int) {
                if (event != DISMISS_EVENT_ACTION) HistoryStore.forget(this@MainActivity, removed)
            }
        })
    }

    private fun share(it: HItem) {
        val i = Intent(Intent.ACTION_SEND)
        if (it.kind == "text") {
            i.type = "text/plain"
            i.putExtra(Intent.EXTRA_TEXT, it.text)
        } else {
            val uri = ImageProvider.uriFor(this, HistoryStore.file(this, it))
            i.type = it.mime
            i.putExtra(Intent.EXTRA_STREAM, uri)
            i.clipData = ClipData.newRawUri("", uri)
            i.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
        val chooser = Intent.createChooser(i, "Share")
        chooser.putExtra(Intent.EXTRA_EXCLUDE_COMPONENTS, arrayOf(ComponentName(this, SendActivity::class.java)))
        startActivity(chooser)
    }

    private fun loadThumb(it: HItem, view: ImageView) {
        thumbs.get(it.id)?.let { bmp -> view.setImageBitmap(bmp); return }
        view.setImageDrawable(null)
        view.tag = it.id
        val maxW = resources.displayMetrics.widthPixels
        loader.execute {
            try {
                val f = HistoryStore.file(this, it)
                val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                BitmapFactory.decodeFile(f.path, o)
                var s = 1
                while (o.outWidth / (s * 2) >= maxW) s *= 2
                val bmp = BitmapFactory.decodeFile(f.path, BitmapFactory.Options().apply { inSampleSize = s })
                    ?: return@execute
                thumbs.put(it.id, bmp)
                runOnUiThread { if (view.tag == it.id) view.setImageBitmap(bmp) }
            } catch (e: Exception) {
            }
        }
    }

    private fun kb(n: Int) = if (n > 1048576) "%.1f MB".format(n / 1048576.0) else "${maxOf(1, n / 1024)} KB"

    inner class Holder(v: View) : RecyclerView.ViewHolder(v) {
        val badge: TextView = v.findViewById(R.id.badge)
        val time: TextView = v.findViewById(R.id.time)
        val text: TextView = v.findViewById(R.id.text)
        val image: ImageView = v.findViewById(R.id.image)
        val more: Button = v.findViewById(R.id.more)
        val meta: TextView = v.findViewById(R.id.meta)
        val copy: Button = v.findViewById(R.id.copy)
        val send: Button = v.findViewById(R.id.send)
        val share: Button = v.findViewById(R.id.share)
        val delete: Button = v.findViewById(R.id.delete)
        val header: View = v.findViewById(R.id.header)
    }

    inner class HistoryAdapter : RecyclerView.Adapter<Holder>() {
        init {
            setHasStableIds(true)
        }

        override fun getItemCount() = shown.size
        override fun getItemId(position: Int) = shown[position].id

        override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) =
            Holder(LayoutInflater.from(parent.context).inflate(R.layout.item_history, parent, false))

        override fun onBindViewHolder(h: Holder, position: Int) {
            val it = shown[position]
            val ctx = this@MainActivity
            val incoming = it.dir == "in"
            val typ = if (incoming) (it.type ?: "pc") else Net.deviceType(ctx)
            h.badge.text = if (incoming) typeName(typ) else "Sent"
            val icon = androidx.core.content.ContextCompat.getDrawable(ctx, typeIcon(typ))?.mutate()
            val px = (14 * resources.displayMetrics.density).toInt()
            icon?.setBounds(0, 0, px, px)
            h.badge.setCompoundDrawablesRelative(icon, null, null, null)
            h.badge.compoundDrawablePadding = (4 * resources.displayMetrics.density).toInt()
            h.badge.compoundDrawableTintList = android.content.res.ColorStateList.valueOf(color(
                if (incoming) com.google.android.material.R.attr.colorOnPrimaryContainer
                else com.google.android.material.R.attr.colorOnSecondaryContainer))
            h.badge.backgroundTintList = android.content.res.ColorStateList.valueOf(color(
                if (incoming) com.google.android.material.R.attr.colorPrimaryContainer
                else com.google.android.material.R.attr.colorSecondaryContainer))
            h.badge.setTextColor(color(
                if (incoming) com.google.android.material.R.attr.colorOnPrimaryContainer
                else com.google.android.material.R.attr.colorOnSecondaryContainer))
            val who = if (incoming) "From " + (it.pc ?: "PC") else "Sent from this ${typeName(typ).lowercase()}"
            h.time.text = "$who · " + whenText(ctx, it.time)
            h.header.contentDescription = (if (incoming) "${typeName(typ)}. " else "") + who + ", " + whenText(ctx, it.time)
            h.header.isFocusable = true
            androidx.core.view.ViewCompat.setAccessibilityHeading(h.header, true)

            if (it.kind == "image") {
                h.text.visibility = View.GONE
                h.more.visibility = View.GONE
                h.image.visibility = View.VISIBLE
                h.image.contentDescription = "Image, ${it.w} by ${it.h}"
                loadThumb(it, h.image)
                h.meta.text = "${it.w} × ${it.h} · ${kb(it.size)}"
            } else {
                h.image.visibility = View.GONE
                h.text.visibility = View.VISIBLE
                val full = it.text ?: ""
                val long = full.length > 300 || full.count { c -> c == '\n' } > 5
                val open = it.id in expanded
                h.text.text = full
                h.text.maxLines = if (long && !open) 6 else Int.MAX_VALUE
                h.more.visibility = if (long) View.VISIBLE else View.GONE
                h.more.text = if (open) "Show less" else "Show all"
                h.more.setOnClickListener { _ ->
                    if (open) expanded.remove(it.id) else expanded.add(it.id)
                    notifyItemChanged(h.bindingAdapterPosition)
                }
                h.meta.text = "%,d character%s".format(it.size, if (it.size == 1) "" else "s")
            }
            h.copy.setOnClickListener { _ ->
                it.copyToClipboard(ctx)
                snack("Copied: ${it.preview(50)}")
            }
            h.send.setOnClickListener { _ ->
                try {
                    sendPayload(it.payload(ctx))
                } catch (e: Exception) {
                    snack("Not sent: ${Net.friendly(e)}", true)
                }
            }
            h.share.setOnClickListener { _ -> share(it) }
            h.delete.setOnClickListener { _ -> delete(it) }
        }
    }
}

fun typeName(t: String) = when (t) {
    "pc" -> "PC"
    "tablet" -> "Tablet"
    else -> "Phone"
}

fun typeIcon(t: String) = when (t) {
    "pc" -> R.drawable.ic_pc
    "tablet" -> R.drawable.ic_tablet
    else -> R.drawable.ic_phone
}
