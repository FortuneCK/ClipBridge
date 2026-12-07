package app.clipbridge

import android.Manifest
import android.app.StatusBarManager
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.drawable.Icon
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.view.MenuItem
import android.view.View
import android.widget.Button
import android.widget.EditText
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import com.google.android.material.materialswitch.MaterialSwitch
import com.google.mlkit.common.MlKitException
import com.google.mlkit.vision.barcode.common.Barcode
import com.google.mlkit.vision.codescanner.GmsBarcodeScannerOptions
import com.google.mlkit.vision.codescanner.GmsBarcodeScanning
import java.util.concurrent.ExecutorCompletionService
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

class SettingsActivity : AppCompatActivity() {
    private lateinit var host: EditText
    private lateinit var port: EditText
    private lateinit var code: EditText
    private lateinit var status: TextView
    private lateinit var receive: MaterialSwitch
    private lateinit var manual: View

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_settings)
        title = "Settings"
        supportActionBar?.setDisplayHomeAsUpEnabled(true)
        val p = prefs(this)

        host = findViewById(R.id.host)
        port = findViewById(R.id.port)
        code = findViewById(R.id.code)
        status = findViewById(R.id.status)
        receive = findViewById(R.id.receive)
        manual = findViewById(R.id.manual)

        host.setText(p.getString("host", ""))
        port.setText(p.getString("port", "8765"))
        code.setText(p.getString("code", ""))

        findViewById<Button>(R.id.scan).setOnClickListener { scan() }
        findViewById<Button>(R.id.find).setOnClickListener { findPc() }
        val toggle = findViewById<Button>(R.id.manualToggle)
        fun showManual(on: Boolean) {
            manual.visibility = if (on) View.VISIBLE else View.GONE
            toggle.text = if (on) "Hide details" else "Enter details yourself"
        }
        showManual((p.getString("host", "") ?: "").isNotEmpty())
        toggle.setOnClickListener { showManual(manual.visibility != View.VISIBLE) }
        findViewById<Button>(R.id.test).setOnClickListener { saveAndTest() }

        receive.isChecked = p.getBoolean("receive", false)
        receive.setOnCheckedChangeListener { _, on -> setReceive(on) }
        findViewById<MaterialSwitch>(R.id.autoCopy).apply {
            isChecked = p.getBoolean("autoCopy", true)
            setOnCheckedChangeListener { _, on -> prefs(this@SettingsActivity).edit().putBoolean("autoCopy", on).apply() }
        }
        findViewById<Button>(R.id.battery).setOnClickListener { askBattery() }
        findViewById<Button>(R.id.tile).apply {
            if (Build.VERSION.SDK_INT >= 33) setOnClickListener { addTile() } else visibility = View.GONE
        }
        findViewById<TextView>(R.id.about).text =
            "ClipBridge ${packageManager.getPackageInfo(packageName, 0).versionName} · History keeps the last 300 items"

        setupTransport()
        handlePairLink(intent)
    }

    // ---------- Wi-Fi or Bluetooth ----------

    private fun setupTransport() {
        val group = findViewById<com.google.android.material.button.MaterialButtonToggleGroup>(R.id.transport)
        val bt = Net.usesBluetooth(this)
        group.check(if (bt) R.id.tBt else R.id.tWifi)
        showTransport(bt)
        group.addOnButtonCheckedListener { _, id, checked ->
            if (!checked) return@addOnButtonCheckedListener
            val useBt = id == R.id.tBt
            if (useBt == Net.usesBluetooth(this)) return@addOnButtonCheckedListener
            prefs(this).edit().putString("transport", if (useBt) "bluetooth" else "wifi").apply()
            BtLink.close()
            showTransport(useBt)
            if (useBt && !BtLink.hasPermission(this)) askBtPermission()
            restartSync()
            say(if (useBt) "Now using Bluetooth." else "Now using Wi-Fi.")
        }
        findViewById<Button>(R.id.btChoose).setOnClickListener { choosePc() }
        findViewById<Button>(R.id.btConnect).setOnClickListener { connectBt() }
        findViewById<Button>(R.id.disconnect).setOnClickListener { disconnect() }
    }

    private fun showTransport(bt: Boolean) {
        findViewById<View>(R.id.btSection).visibility = if (bt) View.VISIBLE else View.GONE
        findViewById<View>(R.id.wifiSection).visibility = if (bt) View.GONE else View.VISIBLE
        val p = prefs(this)
        // The chosen PC may since have been unpaired in Android's Bluetooth settings.
        val addr = p.getString("btAddress", "") ?: ""
        var note = ""
        if (addr.isNotEmpty() && BtLink.hasPermission(this)) {
            val stillPaired = try {
                BtLink.pairedDevices(this).any { it.address == addr }
            } catch (e: Exception) {
                true // Bluetooth off: can't tell, keep it
            }
            if (!stillPaired) {
                p.edit().remove("btAddress").remove("btName").apply()
                BtLink.close()
                note = " (the one chosen before is no longer paired with this device)"
            }
        }
        findViewById<TextView>(R.id.btPc).text =
            p.getString("btName", null)?.let { "PC: $it" } ?: "No PC chosen yet$note"
        findViewById<Button>(R.id.btConnect).text =
            if (Net.isPaired(this)) "Connect over Bluetooth" else "Connect (you'll allow it on the PC)"
        val paired = Net.isPaired(this)
        findViewById<View>(R.id.disconnect).visibility = if (paired) View.VISIBLE else View.GONE
        if (paired && status.visibility != View.VISIBLE) {
            val hub = p.getString("hubName", null) ?: "your PC"
            say("Connected to $hub" + if (bt) " over Bluetooth." else " over Wi-Fi.")
        }
    }

    private fun askBtPermission() {
        if (Build.VERSION.SDK_INT >= 31) requestPermissions(arrayOf(Manifest.permission.BLUETOOTH_CONNECT), 2)
    }

    override fun onRequestPermissionsResult(requestCode: Int, permissions: Array<out String>, grantResults: IntArray) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        if (requestCode == 2) {
            if (grantResults.firstOrNull() == PackageManager.PERMISSION_GRANTED) choosePc()
            else say("ClipBridge needs the Nearby devices permission to use Bluetooth.")
        }
    }

    @android.annotation.SuppressLint("MissingPermission")
    private fun choosePc() {
        if (!BtLink.hasPermission(this)) {
            askBtPermission(); return
        }
        val adapter = getSystemService(android.bluetooth.BluetoothManager::class.java)?.adapter
        if (adapter == null) {
            say("This device has no Bluetooth."); return
        }
        if (!adapter.isEnabled) {
            MaterialAlertDialogBuilder(this)
                .setTitle("Bluetooth is off")
                .setMessage("Turn Bluetooth on to choose your PC.")
                .setPositiveButton("Turn on") { _, _ ->
                    try {
                        startActivity(Intent(android.bluetooth.BluetoothAdapter.ACTION_REQUEST_ENABLE))
                    } catch (e: Exception) {
                        startActivity(Intent(Settings.ACTION_BLUETOOTH_SETTINGS))
                    }
                }
                .setNegativeButton("Cancel", null)
                .show()
            return
        }
        val devices = try {
            BtLink.pairedDevices(this)
        } catch (e: Exception) {
            say(Net.friendly(e)); return
        }
        if (devices.isEmpty()) {
            MaterialAlertDialogBuilder(this)
                .setTitle("No paired devices")
                .setMessage("First pair this device with your PC in Android's Bluetooth settings (and accept it on the PC). Then come back and choose it here.")
                .setPositiveButton("Open Bluetooth settings") { _, _ -> startActivity(Intent(Settings.ACTION_BLUETOOTH_SETTINGS)) }
                .setNegativeButton("Cancel", null)
                .show()
            return
        }
        val current = prefs(this).getString("btAddress", "")
        val labels = devices.map { d ->
            val pc = d.bluetoothClass?.majorDeviceClass == android.bluetooth.BluetoothClass.Device.Major.COMPUTER
            (d.name ?: d.address) + (if (pc) " (computer)" else "") + (if (d.address == current) ", chosen" else "")
        }
        MaterialAlertDialogBuilder(this)
            .setTitle("Choose your PC")
            .setItems(labels.toTypedArray()) { _, i ->
                val d = devices[i]
                val changed = d.address != current
                prefs(this).edit().putString("btAddress", d.address).putString("btName", d.name ?: d.address).apply()
                BtLink.close()
                if (changed) status.visibility = View.GONE
                showTransport(true)
                connectBt()
            }
            .setNeutralButton("Bluetooth settings") { _, _ -> startActivity(Intent(Settings.ACTION_BLUETOOTH_SETTINGS)) }
            .setNegativeButton("Cancel", null)
            .show()
    }

    private fun connectBt() {
        val p = prefs(this)
        if ((p.getString("btAddress", "") ?: "").isEmpty()) {
            choosePc(); return
        }
        val pcName = p.getString("btName", null) ?: "your PC"
        val paired = Net.isPaired(this)
        say(if (paired) "Connecting over Bluetooth… this can take a few seconds."
            else "Asking $pcName… In ClipBridge on the PC, choose Allow.")
        Thread {
            try {
                val name = if (paired) Net.ping(this) else Net.pair(this, null, 0, "")
                say("Connected to $name over Bluetooth.")
                runOnUiThread {
                    showTransport(true)
                    if (!receive.isChecked) receive.isChecked = true else restartSync()
                }
            } catch (e: Exception) {
                say(Net.friendly(e))
                runOnUiThread { showTransport(true) }
            }
        }.start()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handlePairLink(intent)
    }

    override fun onOptionsItemSelected(item: MenuItem): Boolean {
        if (item.itemId == android.R.id.home) {
            finish(); return true
        }
        return super.onOptionsItemSelected(item)
    }

    override fun onResume() {
        super.onResume()
        showTransport(Net.usesBluetooth(this))
    }

    override fun onPause() {
        save()
        super.onPause()
    }

    // Typed details are only stored by a successful pairing (Net.pair).
    private fun save() {}

    private fun say(s: String) {
        runOnUiThread {
            status.visibility = View.VISIBLE
            status.text = s
        }
    }

    // ---------- QR pairing ----------

    private fun scan() {
        val options = GmsBarcodeScannerOptions.Builder()
            .setBarcodeFormats(Barcode.FORMAT_QR_CODE)
            .build()
        GmsBarcodeScanning.getClient(this, options).startScan()
            .addOnSuccessListener { b ->
                val raw = b.rawValue ?: ""
                if (raw.startsWith("clipbridge://", ignoreCase = true)) pair(Uri.parse(raw))
                else say("That isn't a ClipBridge code. Scan the code in the PC's Connect phone tab.")
            }
            .addOnCanceledListener { }
            .addOnFailureListener { e ->
                val msg = if (e is MlKitException && e.errorCode == MlKitException.UNAVAILABLE)
                    "The scanner is still downloading in Google Play services. Try again in a minute, or use Find my PC."
                else "Couldn't start the scanner: ${e.message}. You can use Find my PC instead."
                say(msg)
            }
    }

    private fun handlePairLink(i: Intent?) {
        val data = i?.data ?: return
        if (i.action == Intent.ACTION_VIEW && data.scheme == "clipbridge") {
            pair(data)
            i.data = null
        }
    }

    /** Pairs from a clipbridge://pair link: finds which of the PC's addresses answers, then pairs once. */
    private fun pair(uri: Uri) {
        val hosts = (uri.getQueryParameter("h") ?: "").split(',').map { it.trim() }.filter { it.isNotEmpty() }
        val portNum = uri.getQueryParameter("p")?.toIntOrNull() ?: 8765
        val pairCode = uri.getQueryParameter("c") ?: ""
        val name = uri.getQueryParameter("n") ?: "your PC"
        val wantId = uri.getQueryParameter("i")
        if (hosts.isEmpty() || pairCode.isEmpty()) {
            say("That QR code is missing details. Make a new one on the PC and scan again.")
            return
        }
        say("Connecting to $name…")
        Thread {
            var joined = false
            val pool = Executors.newFixedThreadPool(hosts.size.coerceAtMost(6))
            val cs = ExecutorCompletionService<String?>(pool)
            hosts.forEach { h ->
                cs.submit {
                    try {
                        val r = Net.hello(h, portNum)
                        if (r != null && (wantId.isNullOrEmpty() || r.first == wantId)) h else null
                    } catch (e: Exception) {
                        joined = true
                        null
                    }
                }
            }
            var host: String? = null
            repeat(hosts.size) {
                if (host == null) host = cs.poll(5, TimeUnit.SECONDS)?.get()
            }
            pool.shutdownNow()
            val result = host?.let { h ->
                try {
                    Result.success(Net.pair(this, h, portNum, pairCode))
                } catch (e: Exception) {
                    Result.failure(e)
                }
            }
            runOnUiThread {
                fillFields()
                when {
                    result?.isSuccess == true -> {
                        say("Connected to ${result.getOrNull()}. Everything copied on your other devices now comes here too.")
                        if (!receive.isChecked) receive.isChecked = true else restartSync()
                    }
                    result != null -> say("Couldn't pair with $name: ${Net.friendly(result.exceptionOrNull()!!)}")
                    joined -> say("$name syncs through another PC. Scan the QR code on that PC instead.")
                    else -> {
                        this.host.setText(hosts.first())
                        port.setText(portNum.toString())
                        code.setText(pairCode)
                        say("Found $name's details, but couldn't reach it. Check both are on the same Wi-Fi and ClipBridge is running on the PC, then tap Save and connect.")
                        manual.visibility = View.VISIBLE
                    }
                }
            }
        }.start()
    }

    private fun fillFields() {
        val p = prefs(this)
        host.setText(p.getString("host", ""))
        port.setText(p.getString("port", "8765"))
        code.setText(p.getString("code", ""))
    }

    // ---------- other ways to connect ----------

    private fun findPc() {
        say("Looking for ClipBridge on this Wi-Fi…")
        val portNum = port.text.toString().trim().toIntOrNull() ?: 8765
        Thread {
            val found = try {
                Net.discover(this, portNum)
            } catch (e: Exception) {
                emptyList()
            }
            runOnUiThread {
                when (found.size) {
                    0 -> say("No PC found. Check ClipBridge is running on the PC and both are on the same Wi-Fi.")
                    1 -> use(found[0])
                    else -> MaterialAlertDialogBuilder(this)
                        .setTitle("Pick your PC")
                        .setItems(found.map { "${it.name} (${it.ip})" }.toTypedArray()) { _, i -> use(found[i]) }
                        .show()
                }
            }
        }.start()
    }

    private fun use(f: Net.Found) {
        host.setText(f.ip)
        port.setText(f.port.toString())
        val p = prefs(this)
        if (Net.isPaired(this) && f.ip == p.getString("host", "") && f.port.toString() == p.getString("port", "8765")) {
            saveAndTest(); return
        }
        code.setText("")
        say("Found ${f.name}. Asking it… In ClipBridge on the PC, choose Allow.")
        Thread {
            try {
                val name = Net.pair(this, f.ip, f.port, "")
                say("Connected to $name.")
                runOnUiThread {
                    showTransport(false)
                    if (!receive.isChecked) receive.isChecked = true else restartSync()
                }
            } catch (e: Exception) {
                say(Net.friendly(e))
            }
        }.start()
    }

    private fun saveAndTest() {
        val p = prefs(this)
        val h = host.text.toString().trim()
        val pt = port.text.toString().trim().toIntOrNull() ?: 8765
        val c = code.text.toString().trim()
        val sameHub = Net.isPaired(this) && h == p.getString("host", "") && pt.toString() == p.getString("port", "8765")
        if (h.isEmpty()) {
            say("Enter the PC address (shown in ClipBridge on the PC, Devices tab, Pairing details).")
            return
        }
        say(if (sameHub || c.isNotEmpty()) "Connecting…" else "Asking the PC… In ClipBridge on the PC, choose Allow.")
        Thread {
            try {
                val name = if (sameHub) Net.ping(this) else Net.pair(this, h, pt, c)
                say("Connected to $name.")
                runOnUiThread {
                    showTransport(false)
                    if (!receive.isChecked) receive.isChecked = true else restartSync()
                }
            } catch (e: Exception) {
                say(Net.friendly(e))
            }
        }.start()
    }

    private fun disconnect() {
        val hub = prefs(this).getString("hubName", null) ?: "the PC"
        MaterialAlertDialogBuilder(this)
            .setTitle("Disconnect from $hub?")
            .setMessage("This device stops syncing and forgets $hub, including the Bluetooth PC you chose. Your history stays. You can connect again any time.")
            .setPositiveButton("Disconnect") { _, _ ->
                say("Disconnecting…")
                Thread {
                    Net.unpair(this)
                    prefs(this).edit().putBoolean("receive", false).apply()
                    runOnUiThread {
                        SyncService.stop(this)
                        receive.isChecked = false
                        fillFields()
                        status.visibility = View.GONE
                        showTransport(Net.usesBluetooth(this))
                        say("Disconnected. Connect again below whenever you like.")
                    }
                }.start()
            }
            .setNegativeButton("Cancel", null)
            .show()
    }

    private fun restartSync() {
        if (prefs(this).getBoolean("receive", false)) {
            SyncService.stop(this)
            SyncService.start(this)
        }
    }

    private fun setReceive(on: Boolean) {
        save()
        prefs(this).edit().putBoolean("receive", on).apply()
        if (on) {
            if (Build.VERSION.SDK_INT >= 33 &&
                checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
            ) {
                requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), 1)
            }
            SyncService.start(this)
        } else {
            SyncService.stop(this)
        }
    }

    private fun addTile() {
        if (Build.VERSION.SDK_INT < 33) return
        val sbm = getSystemService(StatusBarManager::class.java)
        sbm.requestAddTileService(
            ComponentName(this, ClipTileService::class.java),
            "Send clipboard",
            Icon.createWithResource(this, R.drawable.ic_clip),
            mainExecutor
        ) { result ->
            say(
                when (result) {
                    StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_ADDED -> "Tile added to Quick Settings."
                    StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_ALREADY_ADDED -> "The tile is already in Quick Settings."
                    else -> "Tile not added. You can add it by editing Quick Settings."
                }
            )
        }
    }

    private fun askBattery() {
        val pm = getSystemService(PowerManager::class.java)
        if (pm.isIgnoringBatteryOptimizations(packageName)) {
            say("Already allowed to run in the background.")
            return
        }
        try {
            @Suppress("BatteryLife")
            startActivity(
                Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:$packageName"))
            )
        } catch (e: Exception) {
            startActivity(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS))
        }
    }
}

/** Turns PC-to-phone sync back on after a restart, if it was on. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(ctx: Context, intent: Intent) {
        if (intent.action == Intent.ACTION_BOOT_COMPLETED && prefs(ctx).getBoolean("receive", false)) {
            try {
                SyncService.start(ctx)
            } catch (e: Exception) {
            }
        }
    }
}
