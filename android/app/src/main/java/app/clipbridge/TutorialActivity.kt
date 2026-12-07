package app.clipbridge

import android.animation.ArgbEvaluator
import android.animation.ValueAnimator
import android.annotation.SuppressLint
import android.app.Activity
import android.content.Context
import android.content.Intent
import android.graphics.drawable.GradientDrawable
import android.os.Bundle
import android.view.GestureDetector
import android.view.MotionEvent
import android.view.View
import android.view.animation.OvershootInterpolator
import android.view.animation.PathInterpolator
import android.widget.Button
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import androidx.activity.OnBackPressedCallback
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.ViewCompat
import com.google.android.material.color.MaterialColors
import kotlin.math.abs

/**
 * A short, skippable walkthrough. Shown automatically the first time the app
 * opens, and any time from the main screen's ⋮ menu → How to use ClipBridge.
 */
class TutorialActivity : AppCompatActivity() {

    private data class Step(val icon: Int, val title: String, val body: String)

    private val steps = listOf(
        Step(R.drawable.ic_clip, "Welcome to ClipBridge",
            "Copy on your phone and paste on your PC, or the other way round. Text and images both work."),
        Step(R.drawable.ic_qr, "Connect to your PC",
            "Install ClipBridge on your Windows or Linux PC and open its Devices tab. Then on this phone, go to Settings and tap Scan QR code."),
        Step(R.drawable.ic_send, "Send what you copied",
            "Copy something, then tap Send clipboard on the main screen. Quicker still: add the Send clipboard tile to Quick Settings and send from anywhere."),
        Step(R.drawable.ic_pc, "Get copies from your PC",
            "Turn on Get PC copies automatically in Settings. Anything you copy on the PC arrives here, ready to paste."),
        Step(R.drawable.ic_copy, "Everything in your history",
            "Every item you send or receive is kept on the main screen. Copy it again, send it, share it or delete it. Search and filters help you find things."),
        Step(R.drawable.ic_devices, "More devices, Wi-Fi or Bluetooth",
            "Add other phones, tablets and PCs through your main PC, and see them all under Devices. No Wi-Fi? Switch to Bluetooth in Settings."),
    )

    private lateinit var page: View
    private lateinit var circle: View
    private lateinit var icon: ImageView
    private lateinit var stepText: TextView
    private lateinit var title: TextView
    private lateinit var body: TextView
    private lateinit var dots: LinearLayout
    private lateinit var back: Button
    private lateinit var next: Button
    private lateinit var skip: Button
    private var index = 0
    private var animating = false
    private val smooth = PathInterpolator(0.2f, 0f, 0f, 1f) // Material "emphasized decelerate"

    @SuppressLint("ClickableViewAccessibility")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tutorial)
        page = findViewById(R.id.page)
        circle = findViewById(R.id.iconCircle)
        icon = findViewById(R.id.icon)
        stepText = findViewById(R.id.step)
        title = findViewById(R.id.title)
        body = findViewById(R.id.body)
        dots = findViewById(R.id.dots)
        back = findViewById(R.id.back)
        next = findViewById(R.id.next)
        skip = findViewById(R.id.skip)
        ViewCompat.setAccessibilityHeading(title, true)

        index = savedInstanceState?.getInt("index") ?: 0
        buildDots()
        show(index, 0, announce = false)
        if (savedInstanceState == null) intro()

        skip.setOnClickListener { finishTutorial() }
        back.setOnClickListener { go(index - 1) }
        next.setOnClickListener { if (index == steps.lastIndex) finishTutorial() else go(index + 1) }

        // Swipe between steps.
        val swipe = GestureDetector(this, object : GestureDetector.SimpleOnGestureListener() {
            override fun onDown(e: MotionEvent) = true
            override fun onFling(e1: MotionEvent?, e2: MotionEvent, vx: Float, vy: Float): Boolean {
                val dx = e2.x - (e1?.x ?: e2.x)
                if (abs(dx) < 80 * resources.displayMetrics.density || abs(vx) < abs(vy)) return false
                if (dx < 0 && index < steps.lastIndex) go(index + 1)
                if (dx > 0 && index > 0) go(index - 1)
                return true
            }
        })
        findViewById<View>(R.id.root).setOnTouchListener { _, ev -> swipe.onTouchEvent(ev) }
        page.setOnTouchListener { _, ev -> swipe.onTouchEvent(ev) }

        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                if (index > 0) go(index - 1) else finishTutorial()
            }
        })
    }

    override fun onSaveInstanceState(out: Bundle) {
        super.onSaveInstanceState(out)
        out.putInt("index", index)
    }

    private fun color(attr: Int) = MaterialColors.getColor(page, attr)
    private fun dp(v: Float) = (v * resources.displayMetrics.density).toInt()

    private fun buildDots() {
        dots.removeAllViews()
        repeat(steps.size) {
            val d = View(this)
            d.background = GradientDrawable().apply { cornerRadius = dp(4f).toFloat() }
            dots.addView(d, LinearLayout.LayoutParams(dp(8f), dp(8f)).apply { marginStart = dp(4f); marginEnd = dp(4f) })
        }
    }

    /** Dots stretch into a pill for the current step and fade their colour. */
    private fun updateDots(animate: Boolean) {
        val on = color(com.google.android.material.R.attr.colorPrimary)
        val off = color(com.google.android.material.R.attr.colorOutlineVariant)
        for (i in 0 until dots.childCount) {
            val d = dots.getChildAt(i)
            val bg = d.background as GradientDrawable
            val lp = d.layoutParams as LinearLayout.LayoutParams
            val toW = dp(if (i == index) 24f else 8f)
            val toC = if (i == index) on else off
            if (!animate) {
                lp.width = toW; d.layoutParams = lp; bg.setColor(toC); d.tag = toC
                continue
            }
            val fromW = lp.width
            val fromC = (d.tag as? Int) ?: off
            if (fromW == toW && fromC == toC) continue
            ValueAnimator.ofFloat(0f, 1f).apply {
                duration = 320
                interpolator = smooth
                addUpdateListener {
                    val f = it.animatedValue as Float
                    lp.width = (fromW + (toW - fromW) * f).toInt()
                    d.layoutParams = lp
                    bg.setColor(ArgbEvaluator().evaluate(f, fromC, toC) as Int)
                }
                start()
            }
            d.tag = toC
        }
    }

    private fun bind(i: Int) {
        val s = steps[i]
        icon.setImageResource(s.icon)
        stepText.text = "Step ${i + 1} of ${steps.size}"
        title.text = s.title
        body.text = s.body
        back.visibility = if (i == 0) View.INVISIBLE else View.VISIBLE
        next.text = if (i == steps.lastIndex) "Get started" else "Next"
        skip.visibility = if (i == steps.lastIndex) View.INVISIBLE else View.VISIBLE
    }

    private fun show(i: Int, dir: Int, announce: Boolean = true) {
        index = i
        bind(i)
        updateDots(animate = dir != 0)
        // Screen readers announce the new step's title (the live region below),
        // while focus stays on Next so it can be pressed again.
        ViewCompat.setAccessibilityLiveRegion(title,
            if (announce) ViewCompat.ACCESSIBILITY_LIVE_REGION_POLITE else ViewCompat.ACCESSIBILITY_LIVE_REGION_NONE)
    }

    /** First appearance: the circle pops in, then the words rise into place. */
    private fun intro() {
        circle.scaleX = 0.6f; circle.scaleY = 0.6f; circle.alpha = 0f
        circle.animate().scaleX(1f).scaleY(1f).alpha(1f).setDuration(520)
            .setInterpolator(OvershootInterpolator(1.6f)).start()
        listOf(stepText, title, body).forEachIndexed { k, v ->
            v.alpha = 0f; v.translationY = dp(16f).toFloat()
            v.animate().alpha(1f).translationY(0f).setStartDelay(140L + 70L * k)
                .setDuration(420).setInterpolator(smooth).start()
        }
    }

    /** Slide the old step out and the new one in, in the direction of travel. */
    private fun go(target: Int) {
        if (target !in steps.indices || target == index || animating) return
        val dir = if (target > index) 1 else -1
        val shift = dp(56f).toFloat()
        animating = true
        page.animate().translationX(-dir * shift).alpha(0f).setDuration(150)
            .setInterpolator(PathInterpolator(0.3f, 0f, 0.8f, 0.15f))
            .withEndAction {
                show(target, dir)
                page.translationX = dir * shift
                circle.scaleX = 0.82f; circle.scaleY = 0.82f
                circle.rotation = dir * -12f
                circle.animate().scaleX(1f).scaleY(1f).rotation(0f).setDuration(460)
                    .setInterpolator(OvershootInterpolator(1.4f)).start()
                page.animate().translationX(0f).alpha(1f).setDuration(340).setInterpolator(smooth)
                    .withEndAction { animating = false }.start()
            }.start()
    }

    private fun finishTutorial() {
        markSeen(this)
        if (intent.getBooleanExtra(EXTRA_FIRST_RUN, false) && !Net.isPaired(this)) {
            startActivity(Intent(this, SettingsActivity::class.java))
        }
        finish()
        @Suppress("DEPRECATION")
        overridePendingTransition(android.R.anim.fade_in, android.R.anim.fade_out)
    }

    companion object {
        const val EXTRA_FIRST_RUN = "firstRun"
        private const val KEY_SEEN = "tutorialSeen"

        fun seen(c: Context) = prefs(c).getBoolean(KEY_SEEN, false)
        fun markSeen(c: Context) = prefs(c).edit().putBoolean(KEY_SEEN, true).apply()

        fun open(from: Activity, firstRun: Boolean = false) {
            from.startActivity(Intent(from, TutorialActivity::class.java).putExtra(EXTRA_FIRST_RUN, firstRun))
        }
    }
}
