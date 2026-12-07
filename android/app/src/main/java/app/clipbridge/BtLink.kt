package app.clipbridge

import android.Manifest
import android.annotation.SuppressLint
import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothManager
import android.bluetooth.BluetoothSocket
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import org.json.JSONObject
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.IOException
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicLong

/**
 * One Bluetooth (RFCOMM) connection to the PC, carrying the same requests as Wi-Fi.
 * Each request has an ID, so a waiting poll and a send can share the link.
 * Frame: 4-byte length + JSON header, 4-byte length + body (matches the PC's bt.go).
 */
object BtLink {
    val SERVICE: UUID = UUID.fromString("6f3b0a52-8d1e-4c47-9a2e-3c5b7e1d9f40")

    /** A Bluetooth problem, already worded for people. */
    class BtException(msg: String) : IOException(msg)

    private class Pending {
        val latch = CountDownLatch(1)
        @Volatile var resp: Net.Resp? = null
        @Volatile var err: IOException? = null
    }

    private var socket: BluetoothSocket? = null
    private var out: DataOutputStream? = null
    private val pending = ConcurrentHashMap<Long, Pending>()
    private val ids = AtomicLong()
    private val writeLock = Any()

    fun hasPermission(ctx: Context) = Build.VERSION.SDK_INT < 31 ||
        ctx.checkSelfPermission(Manifest.permission.BLUETOOTH_CONNECT) == PackageManager.PERMISSION_GRANTED

    /** Devices this phone is paired with in Android's Bluetooth settings, computers first. */
    @SuppressLint("MissingPermission")
    fun pairedDevices(ctx: Context): List<BluetoothDevice> {
        if (!hasPermission(ctx)) throw BtException("Allow ClipBridge to use Nearby devices (Bluetooth) first.")
        val adapter = ctx.getSystemService(BluetoothManager::class.java)?.adapter
            ?: throw BtException("This device has no Bluetooth.")
        if (!adapter.isEnabled) throw BtException("Bluetooth is turned off. Turn it on and try again.")
        return adapter.bondedDevices.orEmpty().sortedWith(compareBy(
            { it.bluetoothClass?.majorDeviceClass != android.bluetooth.BluetoothClass.Device.Major.COMPUTER },
            { it.name ?: it.address }))
    }

    @SuppressLint("MissingPermission")
    @Synchronized
    private fun ensure(ctx: Context): DataOutputStream {
        socket?.let { s -> if (s.isConnected) out?.let { return it } }
        close()
        val p = prefs(ctx)
        val addr = p.getString("btAddress", "") ?: ""
        val name = p.getString("btName", null) ?: "the PC"
        if (addr.isEmpty()) throw BtException("Choose your PC under Settings, Connection, Bluetooth.")
        if (!hasPermission(ctx)) throw BtException("Allow ClipBridge to use Nearby devices (Bluetooth) in Settings.")
        val adapter = ctx.getSystemService(BluetoothManager::class.java)?.adapter
            ?: throw BtException("This device has no Bluetooth.")
        if (!adapter.isEnabled) throw BtException("Bluetooth is turned off on this device.")
        val s = try {
            adapter.getRemoteDevice(addr).createRfcommSocketToServiceRecord(SERVICE).also { it.connect() }
        } catch (e: SecurityException) {
            throw BtException("Allow ClipBridge to use Nearby devices (Bluetooth) in Settings.")
        } catch (e: IOException) {
            throw BtException("Can't reach $name over Bluetooth. Check it's nearby with Bluetooth on, ClipBridge is running there, and \"Allow Bluetooth connections\" is on in its Settings.")
        }
        socket = s
        val o = DataOutputStream(s.outputStream.buffered())
        out = o
        val input = DataInputStream(s.inputStream.buffered())
        Thread({ readLoop(s, input) }, "clipbridge-bt").start()
        return o
    }

    private fun readLoop(s: BluetoothSocket, input: DataInputStream) {
        try {
            while (true) {
                val hl = input.readInt()
                if (hl < 0 || hl > 65536) throw IOException("bad frame")
                val hb = ByteArray(hl).also { input.readFully(it) }
                val bl = input.readInt()
                if (bl < 0 || bl > MAX_BYTES + 1024) throw IOException("bad frame")
                val body = ByteArray(bl).also { input.readFully(it) }
                val h = JSONObject(String(hb, Charsets.UTF_8))
                val hdrs = mutableMapOf<String, String>()
                h.optJSONObject("h")?.let { o -> o.keys().forEach { k -> hdrs[k.lowercase()] = o.optString(k) } }
                pending.remove(h.getLong("id"))?.let { p ->
                    p.resp = Net.Resp(h.optInt("s", 500), hdrs, body)
                    p.latch.countDown()
                }
            }
        } catch (e: Exception) {
            synchronized(this) { if (socket === s) close() }
            failAll(BtException("The Bluetooth connection to the PC dropped."))
        }
    }

    private fun failAll(e: IOException) {
        val all = pending.values.toList()
        pending.clear()
        all.forEach { it.err = e; it.latch.countDown() }
    }

    fun request(ctx: Context, method: String, path: String, headers: Map<String, String>, body: ByteArray, timeoutMs: Int): Net.Resp {
        val o = ensure(ctx)
        val id = ids.incrementAndGet()
        val p = Pending()
        pending[id] = p
        val hdr = JSONObject().put("id", id).put("m", method).put("p", path)
            .put("h", JSONObject(headers as Map<*, *>)).toString().toByteArray()
        try {
            synchronized(writeLock) {
                o.writeInt(hdr.size)
                o.write(hdr)
                o.writeInt(body.size)
                o.write(body)
                o.flush()
            }
        } catch (e: IOException) {
            pending.remove(id)
            close()
            throw BtException("The Bluetooth connection to the PC dropped. Try again.")
        }
        if (!p.latch.await(timeoutMs.toLong(), TimeUnit.MILLISECONDS)) {
            pending.remove(id)
            throw BtException("The PC didn't answer over Bluetooth.")
        }
        p.err?.let { throw it }
        return p.resp ?: throw BtException("No answer over Bluetooth.")
    }

    @Synchronized
    fun close() {
        try {
            socket?.close()
        } catch (e: IOException) {
        }
        socket = null
        out = null
    }
}
