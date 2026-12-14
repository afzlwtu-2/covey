package com.afzaltahir.covey

import android.annotation.SuppressLint
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.MutableContextWrapper
import android.graphics.Bitmap
import android.net.LocalSocket
import android.net.LocalSocketAddress
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.os.Message
import android.os.Process
import android.util.Log
import android.view.View
import android.view.ViewGroup
import android.widget.FrameLayout
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
import android.webkit.ConsoleMessage
import android.webkit.CookieManager
import android.webkit.JavascriptInterface
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import io.flutter.plugin.common.BinaryMessenger
import io.flutter.plugin.common.MethodChannel
import io.flutter.plugin.common.StandardMessageCodec
import io.flutter.plugin.platform.PlatformView
import io.flutter.plugin.platform.PlatformViewFactory
import java.io.File
import java.io.InputStream
import java.io.OutputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.Collections
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/**
 * The terminal's browser: WebView tabs that the user can watch, hide or use in the pane above a
 * local terminal tab (one tab, or two side by side or stacked), and that CLI agents in Covey's
 * Termux can drive over the Chrome DevTools Protocol through [CdpBridge].
 *
 * Without agent control the tabs live only while the pane is open. With agent control on, the
 * bridge listens whenever Covey runs, an agent's first connection starts a tab with no pane
 * (headless, at screen size), and the tabs outlive the pane until the user closes it, so opening
 * the pane shows what the agent is doing. Every tab is its own WebView, so devtools lists one
 * `page` target per tab; `window.__coveyTab.id()` names the tab a target belongs to, and the
 * bridge's `/covey/` endpoints open, switch, close and lay out tabs (see [CdpBridge]).
 */
object TerminalBrowser {
    const val VIEW_TYPE = "dev.covey/terminal_browser"
    private const val TAG = "CoveyBrowser"
    private const val PREFS = DeviceSettings.PREFS_NAME

    private var channel: MethodChannel? = null
    private var appContext: Context? = null
    private val main = Handler(Looper.getMainLooper())

    /** Tab ids, the active tab and the layout; [pages] holds each tab's WebView. Main thread. */
    private val model = BrowserTabs()
    private val pages = HashMap<String, BrowserPlatformView>()

    /** The active tab's page, which the pane's bar and the Flutter calls act on. */
    private val view: BrowserPlatformView? get() = model.active?.let { pages[it] }

    /**
     * The pane slots on screen, newest last: the terminal's and an agent chat's can both be
     * built at once. The newest pane of each slot shows that slot's tab; when it goes, the one
     * before takes it back.
     */
    private val panes = ArrayList<BrowserPane>()

    /** What the Flutter pane reports: normal, maximized or hidden. */
    @Volatile private var paneMode = "normal"
    @Volatile private var cdpWanted = false
    private var bridge: CdpBridge? = null
    private val emitQueued = java.util.concurrent.atomic.AtomicBoolean(false)

    fun register(context: Context, messenger: BinaryMessenger, registry: io.flutter.plugin.platform.PlatformViewRegistry) {
        appContext = context.applicationContext
        cdpWanted = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getBoolean("terminal_browser_cdp", false)
        val methods = MethodChannel(messenger, "dev.covey/terminal_browser")
        channel = methods
        registry.registerViewFactory(VIEW_TYPE, object : PlatformViewFactory(StandardMessageCodec.INSTANCE) {
            override fun create(context: Context, viewId: Int, args: Any?): PlatformView {
                @Suppress("UNCHECKED_CAST")
                val params = args as? Map<String, Any?> ?: emptyMap()
                val slot = ((params["slot"] as? Number)?.toInt() ?: 0).coerceIn(0, 1)
                val pane = BrowserPane(slot, context)
                panes.add(pane)
                if (pages.isEmpty() && slot == 0) {
                    openTab(params["url"] as? String, params["desktop"] != false, params["covey_keyboard"] != false, false)
                } else {
                    val keys = params["covey_keyboard"] != false
                    pages.values.forEach { it.useCoveyKeyboard(keys) }
                }
                relayout()
                notifyState()
                return pane
            }
        })
        methods.setMethodCallHandler { call, result ->
            val web = view?.web
            when (call.method) {
                "load" -> {
                    val url = normalizeUrl(call.argument<String>("url").orEmpty())
                    if (web == null || url == null) result.error("browser", "Enter a web address", null)
                    else { web.loadUrl(url); result.success(url) }
                }
                "back" -> { if (web?.canGoBack() == true) web.goBack(); result.success(null) }
                "forward" -> { if (web?.canGoForward() == true) web.goForward(); result.success(null) }
                "reload" -> { web?.reload(); result.success(null) }
                "stop" -> { web?.stopLoading(); result.success(null) }
                "input" -> {
                    view?.input(call.argument<String>("key").orEmpty(), call.argument<String>("text"))
                    result.success(null)
                }
                "keyboard" -> {
                    val covey = call.argument<Boolean>("covey") == true
                    pages.values.forEach { it.useCoveyKeyboard(covey) }
                    result.success(null)
                }
                "state" -> result.success(if (pages.isEmpty()) emptyMap<String, Any?>() else state())
                "console" -> result.success(view?.console(call.argument<Boolean>("clear") == true) ?: emptyList<Any?>())
                "screenshot" -> {
                    val page = view
                    if (page == null) result.error("browser", "No page is open", null)
                    else result.success(page.screenshot(appContext ?: page.context))
                }
                "pick" -> {
                    val page = view
                    if (page == null) result.error("browser", "No page is open", null)
                    else { page.pick(call.argument<Boolean>("cancel") == true); result.success(null) }
                }
                "desktop" -> {
                    view?.setDesktop(call.argument<Boolean>("enabled") != false)
                    result.success(state())
                }
                "openExternal" -> result.success(openExternal(call.argument<String>("url").orEmpty()))
                "cdp" -> {
                    call.argument<Boolean>("enabled")?.let {
                        cdpWanted = it
                        syncBridge()
                        // Agent control off: tabs no pane shows have no one left to use them.
                        if (!it && panes.isEmpty()) destroyAll()
                    }
                    result.success(cdpStatus())
                }
                "newTab" -> {
                    val raw = call.argument<String>("url").orEmpty()
                    val url = if (raw.isBlank()) "" else normalizeUrl(raw)
                    if (url == null) result.error("browser", "Enter a web address", null)
                    else {
                        val active = view
                        val id = openTab(url, active?.desktop ?: true, active?.coveyKeyboardOn ?: true,
                            call.argument<Boolean>("background") == true)
                        relayout()
                        notifyState()
                        result.success(id)
                    }
                }
                "activate", "closeTab", "layout" -> try {
                    when (call.method) {
                        "activate" -> activate(call.argument<String>("id").orEmpty())
                        "closeTab" -> closeTab(call.argument<String>("id").orEmpty())
                        else -> setLayout(call.arguments as? Map<*, *> ?: emptyMap<String, Any?>(), fromAgent = false)
                    }
                    result.success(state())
                } catch (e: BrowserError) {
                    result.error(e.code, e.message, null)
                }
                "pane" -> {
                    call.argument<String>("pane")?.takeIf { it in PANE_MODES }?.let { paneMode = it }
                    notifyState()
                    result.success(null)
                }
                // The user closed the pane: every tab ends even if an agent was using it.
                "close" -> { destroyAll(); result.success(null) }
                else -> result.notImplemented()
            }
        }
        syncBridge()
        if (pages.isNotEmpty()) notifyState()
    }

    fun normalizeUrl(raw: String): String? {
        val text = raw.trim()
        if (text.isEmpty()) return null
        if (Regex("^[a-zA-Z][a-zA-Z0-9+.-]*:").containsMatchIn(text)) {
            return if (text.startsWith("javascript:", ignoreCase = true)) null else text
        }
        val looksLikeHost = !text.contains(' ') && (text.contains('.') || text.startsWith("localhost") ||
            Regex("^\\d{1,3}(\\.\\d{1,3}){3}(:\\d+)?").containsMatchIn(text))
        return if (looksLikeHost) {
            val local = text.startsWith("localhost") || text.startsWith("127.") || text.startsWith("10.") ||
                text.startsWith("192.168.")
            (if (local) "http://" else "https://") + text
        } else "https://duckduckgo.com/?q=" + Uri.encode(text)
    }

    private fun openExternal(url: String): String {
        val activity = view?.context ?: return "none"
        val target = Uri.parse(url.ifEmpty { view?.web?.url ?: return "none" })
        val intent = Intent(Intent.ACTION_VIEW, target).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        return try {
            activity.startActivity(Intent(intent).setPackage("com.android.chrome"))
            "chrome"
        } catch (_: ActivityNotFoundException) {
            try {
                activity.startActivity(Intent.createChooser(intent, "Open with").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                "chooser"
            } catch (_: ActivityNotFoundException) {
                "none"
            }
        }
    }

    /**
     * A tab changed (address, title, progress, editing): Flutter gets the whole state once per
     * frame. With no tabs there is nothing to send; only [destroyAll] tells Flutter the browser
     * closed.
     */
    internal fun notifyState() {
        if (!emitQueued.compareAndSet(false, true)) return
        main.post {
            emitQueued.set(false)
            if (pages.isNotEmpty()) channel?.invokeMethod("state", state())
        }
    }

    /** Events from the page (an element the user picked) for the Flutter side. */
    internal fun event(name: String, value: Any?) {
        main.post { channel?.invokeMethod(name, value) }
    }

    /**
     * The active tab's page state for the pane's bar, plus every tab, the layout and the pane.
     * Main thread.
     */
    private fun state(): Map<String, Any?> {
        val base = view?.state() ?: emptyMap()
        return base + mapOf(
            "attached" to panes.isNotEmpty(),
            "tab" to model.active,
            "tabs" to tabList(),
            "layout" to layoutMap(),
            "pane" to paneState(),
        )
    }

    private fun paneState() = if (panes.isEmpty()) "hidden" else paneMode

    private fun tabList(): List<Map<String, Any?>> {
        val shown = if (paneState() == "hidden") emptySet() else model.slots().filter { slot ->
            panes.any { it.page === pages[slot] }
        }.toSet()
        return model.ids.map { id ->
            val web = pages[id]?.web
            mapOf(
                "id" to id,
                "url" to (web?.url ?: ""),
                "title" to (web?.title ?: ""),
                "active" to (id == model.active),
                "visible" to (id in shown),
            )
        }
    }

    private fun layoutMap(): Map<String, Any?> = mapOf(
        "mode" to model.mode,
        "tabs" to model.slots(),
        "ratio" to model.ratio,
    )

    /**
     * Opens a tab (parked until a pane shows it) and returns its id. The first tab of a browser
     * is `t1`. Main thread.
     */
    private fun openTab(url: String?, desktop: Boolean, coveyKeyboard: Boolean, background: Boolean): String {
        val app = appContext ?: throw BrowserError(503, "unavailable", "Covey's browser is not ready")
        val id = model.add(background)
        val page = try {
            BrowserPlatformView(id, MutableContextWrapper(app), mapOf(
                "url" to url,
                "desktop" to desktop,
                "covey_keyboard" to coveyKeyboard,
            ))
        } catch (e: Exception) {
            model.close(id)
            throw BrowserError(503, "unavailable", "Could not start a tab: ${e.message}")
        }
        pages[id] = page
        page.park(app)
        return id
    }

    private fun activate(id: String) {
        if (id !in pages) throw BrowserError(404, "unknown_tab", "No tab $id")
        model.activate(id)
        relayout()
        notifyState()
    }

    /** Closes a tab; closing the last one leaves a new empty tab, so the browser stays usable. */
    private fun closeTab(id: String) {
        val page = pages[id] ?: throw BrowserError(404, "unknown_tab", "No tab $id")
        val keys = page.coveyKeyboardOn
        val desktop = page.desktop
        model.close(id)
        pages.remove(id)
        panes.forEach { if (it.page === page) it.show(null) }
        page.destroy()
        if (pages.isEmpty()) openTab("", desktop, keys, false)
        relayout()
        notifyState()
    }

    /**
     * Applies a layout request: mode, the two tabs of a split, the split ratio and the pane
     * (normal, maximized or hidden, which Flutter carries out). A split asked for with a single
     * tab opens an empty second tab. Main thread.
     */
    private fun setLayout(body: Map<*, *>, fromAgent: Boolean) {
        val mode = body["mode"]?.let { it as? String ?: throw BrowserError(400, "bad_mode", "mode must be single, columns or rows") }
        val tabs = body["tabs"]?.let { list ->
            (list as? List<*>)?.map { it as? String ?: throw BrowserError(400, "bad_tabs", "tabs must be tab ids") }
                ?: throw BrowserError(400, "bad_tabs", "tabs must be a list of tab ids")
        }
        val ratio = body["ratio"]?.let { (it as? Number)?.toDouble() ?: throw BrowserError(400, "bad_ratio", "ratio must be a number") }
        val pane = body["pane"]?.let { p ->
            (p as? String)?.takeIf { it in PANE_MODES } ?: throw BrowserError(400, "bad_pane", "pane must be normal, maximized or hidden")
        }
        BrowserTabs.checkMode(mode)
        if (mode != null && mode != BrowserTabs.SINGLE && tabs == null && model.mode == BrowserTabs.SINGLE && model.ids.size < 2) {
            val active = view
            openTab("", active?.desktop ?: true, active?.coveyKeyboardOn ?: true, true)
        }
        model.setLayout(mode, tabs, ratio)
        if (pane != null && fromAgent) {
            if (panes.isNotEmpty()) paneMode = pane
            event("pane", mapOf("pane" to pane))
        }
        relayout()
        notifyState()
    }

    /** Puts each slot's tab into the newest pane of that slot and parks every other tab. Main thread. */
    private fun relayout() {
        val slots = model.slots()
        val shown = HashSet<BrowserPlatformView>()
        for (slot in 0..1) {
            val top = panes.lastOrNull { it.slot == slot }
            val page = slots.getOrNull(slot)?.let { pages[it] }
            panes.forEach { if (it.slot == slot && it !== top) it.show(null) }
            top?.show(page)
            if (top != null && page != null) shown.add(page)
        }
        val app = appContext ?: return
        for (page in pages.values) if (page !in shown) page.park(app)
    }

    /** [pane] went away: the pane before it takes its slot back, or the tabs park or end. */
    internal fun released(pane: BrowserPane) {
        if (!panes.remove(pane)) return
        if (panes.isNotEmpty()) {
            relayout()
            notifyState()
            return
        }
        if (!cdpWanted) {
            destroyAll()
            return
        }
        relayout()
        notifyState()
    }

    /** The user touched a tab's page: in a split, that side becomes the active tab. */
    internal fun touched(id: String) {
        if (model.active == id || id !in pages) return
        model.activate(id)
        relayout()
        notifyState()
    }

    private fun destroyAll() {
        if (pages.isEmpty()) return
        panes.forEach { it.show(null) }
        panes.clear()
        val gone = pages.values.toList()
        pages.clear()
        model.clear()
        gone.forEach { it.destroy() }
        main.post { channel?.invokeMethod("state", mapOf("closed" to true)) }
    }

    /** Runs [work] on the main thread for a bridge thread and returns its result. */
    private fun <T> onMain(work: () -> T): T {
        if (Looper.myLooper() == Looper.getMainLooper()) return work()
        val done = CountDownLatch(1)
        var value: Result<T>? = null
        main.post {
            value = try { Result.success(work()) } catch (e: Throwable) { Result.failure(e) }
            done.countDown()
        }
        if (!done.await(5, TimeUnit.SECONDS)) throw BrowserError(503, "busy", "The app did not answer in time")
        return value!!.getOrThrow()
    }

    /** Starts the first tab for an agent with no pane, from the saved address. Main thread. */
    private fun ensureTab(url: String?): String? {
        if (pages.isNotEmpty()) return null
        if (!cdpWanted) throw BrowserError(409, "cdp_off", "Agent control is off")
        val context = appContext ?: throw BrowserError(503, "unavailable", "Covey's browser is not ready")
        val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        val id = openTab(url ?: prefs.getString("terminal_browser_url", ""), prefs.getBoolean("terminal_browser_desktop", true), true, false)
        log("Tab $id started without the pane for an agent")
        relayout()
        notifyState()
        return id
    }

    /**
     * Makes sure a page exists for an agent's CDP connection, starting one with no pane if
     * needed. Called on a bridge thread; true once a page exists.
     */
    internal fun ensurePage(): Boolean = try {
        onMain { ensureTab(null); pages.isNotEmpty() }
    } catch (e: Exception) {
        log("Could not start the page for an agent: ${e.message}")
        false
    }

    /**
     * Answers a `/covey/` request on a bridge thread: (status, JSON body). See [CdpBridge] for
     * the endpoints.
     */
    internal fun handle(route: BrowserHttp.Route, body: Map<String, Any?>): Pair<Int, Any?> = try {
        when (route.action) {
            "list" -> { onMain { ensureTab(null) }; snapshot() }
            "open" -> {
                val raw = body["url"]?.let { it as? String ?: throw BrowserError(400, "bad_url", "url must be a string") }.orEmpty()
                val url = if (raw.isBlank()) "" else normalizeUrl(raw) ?: throw BrowserError(400, "bad_url", "Not an address: $raw")
                val background = body["background"] == true
                val id = onMain {
                    ensureTab(url) ?: run {
                        val active = view
                        openTab(url, active?.desktop ?: true, active?.coveyKeyboardOn ?: true, background).also {
                            relayout()
                            notifyState()
                        }
                    }
                }
                200 to mapOf("id" to id)
            }
            "activate" -> { onMain { activate(route.id.orEmpty()) }; 200 to mapOf("ok" to true) }
            "close" -> { onMain { closeTab(route.id.orEmpty()) }; 200 to mapOf("ok" to true) }
            "layout" -> { onMain { ensureTab(null); setLayout(body, fromAgent = true) }; snapshot() }
            else -> throw BrowserError(404, "not_found", "No such endpoint")
        }
    } catch (e: BrowserError) {
        e.status to mapOf("code" to e.code, "message" to e.message)
    } catch (e: Exception) {
        500 to mapOf("code" to "internal", "message" to (e.message ?: e.javaClass.simpleName))
    }

    /** `GET /covey/tabs`: the tabs, layout, pane and the active tab's viewport in CSS pixels. */
    private fun snapshot(): Pair<Int, Any?> {
        val (out, page) = onMain {
            mapOf(
                "tabs" to tabList(),
                "layout" to layoutMap(),
                "pane" to paneState(),
            ) to view
        }
        return 200 to (out + mapOf("viewport" to (page?.let { viewport(it) } ?: mapOf("width" to 0, "height" to 0))))
    }

    /** The page's `innerWidth` × `innerHeight`, or its view size over the density if the page does not answer. */
    private fun viewport(page: BrowserPlatformView): Map<String, Any?> {
        val done = CountDownLatch(1)
        var measured: Map<String, Any?>? = null
        main.post {
            try {
                page.web.evaluateJavascript("innerWidth + 'x' + innerHeight") { value ->
                    Regex("(\\d+)x(\\d+)").find(value ?: "")?.let {
                        measured = mapOf("width" to it.groupValues[1].toInt(), "height" to it.groupValues[2].toInt())
                    }
                    done.countDown()
                }
            } catch (_: Exception) {
                done.countDown()
            }
        }
        done.await(800, TimeUnit.MILLISECONDS)
        measured?.let { return it }
        return onMain {
            val density = page.web.resources.displayMetrics.density.takeIf { it > 0 } ?: 1f
            mapOf("width" to (page.web.width / density).toInt(), "height" to (page.web.height / density).toInt())
        }
    }

    /** Devtools and the bridge run while the user has agent control on, with or without a page. */
    @Synchronized
    private fun syncBridge() {
        val want = cdpWanted
        WebView.setWebContentsDebuggingEnabled(want)
        if (want && bridge == null) {
            bridge = CdpBridge(CDP_PORT).also { it.start() }
        } else if (!want) {
            bridge?.stop()
            bridge = null
        }
    }

    private fun cdpStatus(): Map<String, Any?> = mapOf(
        "enabled" to cdpWanted,
        "running" to (bridge?.running == true),
        "port" to CDP_PORT,
        "error" to bridge?.error,
        "refused" to (bridge?.refused ?: 0),
    )

    private val PANE_MODES = setOf("normal", "maximized", "hidden")
    const val CDP_PORT = 9222
    internal fun log(message: String) = Log.i(TAG, message)
}

/**
 * One pane slot on screen (0, or 1 for a split's second tab): its own frame, which shows the
 * tab [TerminalBrowser] puts in that slot. Disposing the pane hands the slot back to the pane
 * before it, or parks the tabs.
 */
internal class BrowserPane(val slot: Int, private val host: Context) : PlatformView {
    private val frame = FrameLayout(host)

    /** The tab this pane shows. */
    var page: BrowserPlatformView? = null
        private set

    /** Shows [next] in this pane (null empties it). */
    fun show(next: BrowserPlatformView?) {
        val current = page
        if (current === next && (next == null || next.web.parent === frame)) return
        if (current != null && current.web.parent === frame) frame.removeView(current.web)
        page = next
        if (next != null) {
            (next.web.parent as? ViewGroup)?.removeView(next.web)
            next.show(host)
            frame.addView(next.web, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
        }
    }

    override fun getView(): View = frame

    override fun dispose() {
        page?.let { if (it.web.parent === frame) frame.removeView(it.web) }
        page = null
        TerminalBrowser.released(this)
    }
}

/** A request the browser refuses: HTTP [status] with a short [code] and a message. */
class BrowserError(val status: Int, val code: String, override val message: String) : Exception(message)

/**
 * Tab ids, the active tab, recency and the split layout, without WebViews. Ids are `t1`, `t2`…
 * in opening order, never reused while the browser runs, and start again at `t1` after [clear]. A split shows two tabs
 * ([slots], left/top first); activating a tab outside the split puts it in the active tab's slot.
 */
class BrowserTabs {
    val ids = ArrayList<String>()
    var active: String? = null
        private set
    var mode = SINGLE
        private set
    var ratio = 0.5
        private set
    private var pair: List<String> = emptyList()

    /** Least recently used first; the active tab is last. */
    private val recent = ArrayList<String>()
    private var next = 1

    /** The tabs on screen in slot order: the active one, or a split's two. */
    fun slots(): List<String> = if (mode == SINGLE) listOfNotNull(active) else pair

    /** Opens a tab; a background tab becomes the most recent one after the active tab. */
    fun add(background: Boolean): String {
        val id = "t${next++}"
        ids.add(id)
        if (background && active != null) recent.add(recent.size - 1, id) else activate(id)
        return id
    }

    fun activate(id: String) {
        require(id in ids) { "No tab $id" }
        if (mode != SINGLE && id !in pair) {
            val slot = pair.indexOf(active).takeIf { it >= 0 } ?: 0
            pair = pair.toMutableList().also { it[slot] = id }
        }
        active = id
        recent.remove(id)
        recent.add(id)
    }

    /** Closes a tab: a split keeps its other tab and refills the slot with the most recent tab. */
    fun close(id: String): Boolean {
        if (!ids.remove(id)) return false
        recent.remove(id)
        if (mode != SINGLE && id in pair) {
            val slot = pair.indexOf(id)
            val other = pair[1 - slot]
            val fill = recent.lastOrNull { it != other }
            if (fill == null) {
                mode = SINGLE
                pair = emptyList()
            } else {
                pair = pair.toMutableList().also { it[slot] = fill }
            }
            if (active == id) active = other
        } else if (active == id) {
            active = recent.lastOrNull()
        }
        active?.let { recent.remove(it); recent.add(it) }
        return true
    }

    /** Forgets every tab; the next one is `t1` again (the browser closed). */
    fun clear() {
        ids.clear()
        recent.clear()
        active = null
        mode = SINGLE
        pair = emptyList()
        next = 1
    }

    /**
     * Sets the layout; null fields keep their value. A split with no [tabs] keeps the current
     * split's tabs, or shows the active tab and the most recent other one. [ratio] is clamped to
     * 0.2–0.8. Nothing changes when the request is refused.
     */
    fun setLayout(mode: String?, tabs: List<String>?, ratio: Double?) {
        checkMode(mode)
        val m = mode ?: this.mode
        if (ratio != null && ratio.isNaN()) throw BrowserError(400, "bad_ratio", "ratio must be a number")
        tabs?.forEach { if (it !in ids) throw BrowserError(404, "unknown_tab", "No tab $it") }
        val chosen: List<String> = if (m == SINGLE) {
            if (tabs != null && tabs.size > 1) throw BrowserError(400, "bad_tabs", "Single mode shows one tab")
            emptyList()
        } else when {
            tabs != null -> {
                if (tabs.size != 2 || tabs[0] == tabs[1]) throw BrowserError(400, "bad_tabs", "A split needs two different tabs")
                tabs
            }
            this.mode != SINGLE -> pair
            else -> {
                val a = active ?: throw BrowserError(409, "no_tabs", "No tab is open")
                val b = recent.lastOrNull { it != a } ?: throw BrowserError(409, "one_tab", "A split needs a second tab")
                listOf(a, b)
            }
        }
        ratio?.let { this.ratio = it.coerceIn(MIN_RATIO, MAX_RATIO) }
        if (m == SINGLE) {
            // Leaving a split keeps the active tab on screen.
            this.mode = SINGLE
            pair = emptyList()
            tabs?.firstOrNull()?.let { activate(it) }
        } else {
            this.mode = m
            pair = chosen
            val current = active
            if (current == null || current !in pair) activate(pair[0])
        }
    }

    companion object {
        const val SINGLE = "single"
        const val COLUMNS = "columns"
        const val ROWS = "rows"
        const val MIN_RATIO = 0.2
        const val MAX_RATIO = 0.8

        fun checkMode(mode: String?) {
            if (mode != null && mode != SINGLE && mode != COLUMNS && mode != ROWS) {
                throw BrowserError(400, "bad_mode", "mode must be single, columns or rows")
            }
        }
    }
}

/**
 * The bridge's own small HTTP: finding the end of a request head, reading its request line and
 * headers, routing `/covey/` paths and writing JSON. No Android classes, so it is unit-tested.
 */
object BrowserHttp {
    const val MAX_HEAD = 16 * 1024
    const val MAX_BODY = 64 * 1024

    data class Head(val method: String, val path: String, val headers: Map<String, String>) {
        val contentLength: Int get() = headers["content-length"]?.trim()?.toIntOrNull() ?: 0
    }

    data class Route(val action: String, val id: String? = null)

    /** The index just past the blank line that ends the head in [buf]`[0, len)`, or -1. */
    fun headEnd(buf: ByteArray, len: Int): Int {
        for (i in 3 until len) {
            if (buf[i] == '\n'.code.toByte() && buf[i - 1] == '\r'.code.toByte() &&
                buf[i - 2] == '\n'.code.toByte() && buf[i - 3] == '\r'.code.toByte()) return i + 1
        }
        return -1
    }

    /** The request line and headers (names lowercased), or null if this is not an HTTP request. */
    fun parseHead(text: String): Head? {
        val lines = text.split("\r\n")
        val parts = lines.firstOrNull()?.split(' ') ?: return null
        if (parts.size != 3 || !parts[2].startsWith("HTTP/") || parts[0].isEmpty()) return null
        val headers = HashMap<String, String>()
        for (line in lines.drop(1)) {
            val colon = line.indexOf(':')
            if (colon > 0) headers[line.substring(0, colon).trim().lowercase()] = line.substring(colon + 1).trim()
        }
        return Head(parts[0].uppercase(), parts[1], headers)
    }

    /** True for the paths Covey answers itself instead of passing to WebView devtools. */
    fun isCovey(path: String) = path.startsWith("/covey/")

    /**
     * The action for a `/covey/` request: list, open, activate, close or layout; `method` for a
     * known path asked with the wrong method, `not_found` otherwise.
     */
    fun route(method: String, rawPath: String): Route {
        val path = rawPath.substringBefore('?').trimEnd('/')
        val parts = path.split('/').filter { it.isNotEmpty() }
        if (parts.firstOrNull() != "covey") return Route("not_found")
        fun only(expected: String, action: String, id: String? = null) =
            if (method == expected) Route(action, id) else Route("method")
        return when {
            parts.size == 2 && parts[1] == "tabs" -> when (method) {
                "GET" -> Route("list")
                "POST" -> Route("open")
                else -> Route("method")
            }
            parts.size == 4 && parts[1] == "tabs" && parts[3] == "activate" -> only("POST", "activate", parts[2])
            parts.size == 4 && parts[1] == "tabs" && parts[3] == "close" -> only("POST", "close", parts[2])
            parts.size == 2 && parts[1] == "layout" -> when (method) {
                "POST" -> Route("layout")
                "GET" -> Route("list")
                else -> Route("method")
            }
            else -> Route("not_found")
        }
    }

    /** A complete HTTP/1.1 response that closes the connection. */
    fun response(status: Int, json: String): ByteArray {
        val body = json.toByteArray(Charsets.UTF_8)
        val reason = when (status) {
            200 -> "OK"
            400 -> "Bad Request"
            404 -> "Not Found"
            405 -> "Method Not Allowed"
            409 -> "Conflict"
            413 -> "Payload Too Large"
            503 -> "Service Unavailable"
            else -> "Error"
        }
        val head = "HTTP/1.1 $status $reason\r\nContent-Type: application/json\r\n" +
            "Content-Length: ${body.size}\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n"
        return head.toByteArray(Charsets.US_ASCII) + body
    }

    /** JSON text for maps, lists, strings, numbers, booleans and null. */
    fun json(value: Any?): String = StringBuilder().also { write(it, value) }.toString()

    private fun write(out: StringBuilder, value: Any?) {
        when (value) {
            null -> out.append("null")
            is String -> {
                out.append('"')
                for (c in value) when {
                    c == '"' -> out.append("\\\"")
                    c == '\\' -> out.append("\\\\")
                    c == '\n' -> out.append("\\n")
                    c == '\r' -> out.append("\\r")
                    c == '\t' -> out.append("\\t")
                    c < ' ' || c == ' ' || c == ' ' -> out.append(String.format("\\u%04x", c.code))
                    else -> out.append(c)
                }
                out.append('"')
            }
            is Boolean -> out.append(value)
            is Double -> out.append(if (value.isFinite()) value.toString() else "null")
            is Float -> write(out, value.toDouble())
            is Number -> out.append(value.toString())
            is Map<*, *> -> {
                out.append('{')
                var first = true
                for ((k, v) in value) {
                    if (!first) out.append(',')
                    first = false
                    write(out, k.toString())
                    out.append(':')
                    write(out, v)
                }
                out.append('}')
            }
            is Iterable<*> -> {
                out.append('[')
                var first = true
                for (v in value) {
                    if (!first) out.append(',')
                    first = false
                    write(out, v)
                }
                out.append(']')
            }
            else -> write(out, value.toString())
        }
    }
}

@SuppressLint("SetJavaScriptEnabled")
class BrowserPlatformView(val tabId: String, context: MutableContextWrapper, params: Map<String, Any?>) {
    val context: MutableContextWrapper = context
    @Volatile private var coveyKeyboard = params["covey_keyboard"] != false
    val coveyKeyboardOn: Boolean get() = coveyKeyboard

    /** Out of every pane, laid out at screen size with the app's context. */
    private var parked = false
    private var inputConnection: InputConnection? = null
    private var editing = false

    /** The page reported focus in one of its fields; its editor may still be on its way. */
    private var fieldFocused = false
    private var editorRetries = 0

    /** Asks the input method for the page's current editor, so the editing state follows it. */
    private val refreshEditor = Runnable {
        if (!coveyKeyboard || !web.hasFocus()) return@Runnable
        val ime = context.getSystemService(Context.INPUT_METHOD_SERVICE) as InputMethodManager
        ime.restartInput(web)
    }

    private fun scheduleEditorRefresh(delay: Long) {
        web.postDelayed(refreshEditor, delay)
    }

    val web: WebView = object : WebView(context) {
        override fun onCreateInputConnection(attrs: EditorInfo): InputConnection? {
            val connection = super.onCreateInputConnection(attrs)
            if (!coveyKeyboard) return connection
            inputConnection = connection
            updateEditing(connection != null)
            if (connection != null) {
                editorRetries = 0
            } else if (fieldFocused && editorRetries > 0) {
                // Chromium reports the field's editor a moment after the page focuses it.
                editorRetries--
                scheduleEditorRefresh(EDITOR_RETRY_DELAY)
            }
            return null
        }

        override fun onFocusChanged(focused: Boolean, direction: Int, rect: android.graphics.Rect?) {
            super.onFocusChanged(focused, direction, rect)
            if (!focused) {
                updateEditing(false)
            } else {
                // A page field that kept DOM focus while the view lost focus does not start a
                // new input session when tapped again, so ask for its current editor.
                scheduleEditorRefresh(0)
            }
        }

        override fun onTouchEvent(event: MotionEvent): Boolean {
            // In a split, the side the user touches becomes the active tab.
            if (event.actionMasked == MotionEvent.ACTION_DOWN) TerminalBrowser.touched(tabId)
            val handled = super.onTouchEvent(event)
            if (coveyKeyboard && event.actionMasked == MotionEvent.ACTION_UP) {
                // Chromium does not restart input for every tap: not for a field that already
                // has DOM focus, and not after a navigation for fields marked inputmode=none.
                // Ask again once the tap has reached the page, so the editing state follows it.
                for (delay in EDITOR_CHECK_DELAYS) scheduleEditorRefresh(delay)
            }
            return handled
        }
    }
    private var mobileAgent: String = ""
    var desktop = true
        private set
    private var progress = 100

    private fun updateEditing(value: Boolean) {
        // Always report an active editor: the Flutter side may have dropped its editing state
        // (Back hides the keys) while this side still has the same field.
        if (editing == value && !value) return
        editing = value
        if (!value) inputConnection = null
        TerminalBrowser.notifyState()
    }

    fun useCoveyKeyboard(value: Boolean) {
        if (coveyKeyboard == value) return
        coveyKeyboard = value
        web.evaluateJavascript("window.__coveyIme && window.__coveyIme.sync()", null)
        updateEditing(false)
        val ime = context.getSystemService(Context.INPUT_METHOD_SERVICE) as InputMethodManager
        if (value) ime.hideSoftInputFromWindow(web.windowToken, 0)
        ime.restartInput(web)
    }

    fun input(key: String, text: String?) {
        val connection = inputConnection ?: return
        if (text != null) {
            connection.commitText(text, 1)
            return
        }
        val code = when (key) {
            "ctrl-a" -> { connection.performContextMenuAction(android.R.id.selectAll); return }
            "ctrl-c" -> { connection.performContextMenuAction(android.R.id.copy); return }
            "ctrl-x" -> { connection.performContextMenuAction(android.R.id.cut); return }
            "enter" -> KeyEvent.KEYCODE_ENTER
            "backspace" -> KeyEvent.KEYCODE_DEL
            "delete" -> KeyEvent.KEYCODE_FORWARD_DEL
            "left" -> KeyEvent.KEYCODE_DPAD_LEFT
            "right" -> KeyEvent.KEYCODE_DPAD_RIGHT
            "up" -> KeyEvent.KEYCODE_DPAD_UP
            "down" -> KeyEvent.KEYCODE_DPAD_DOWN
            "tab" -> KeyEvent.KEYCODE_TAB
            else -> return
        }
        connection.sendKeyEvent(KeyEvent(KeyEvent.ACTION_DOWN, code))
        connection.sendKeyEvent(KeyEvent(KeyEvent.ACTION_UP, code))
    }

    init {
        web.setBackgroundColor(android.graphics.Color.WHITE)
        val settings = web.settings
        mobileAgent = settings.userAgentString
        settings.javaScriptEnabled = true
        settings.domStorageEnabled = true
        @Suppress("DEPRECATION")
        settings.databaseEnabled = true
        settings.setSupportZoom(true)
        settings.builtInZoomControls = true
        settings.displayZoomControls = false
        settings.mediaPlaybackRequiresUserGesture = true
        settings.mixedContentMode = WebSettings.MIXED_CONTENT_COMPATIBILITY_MODE
        // A target="_blank" link or window.open replaces the page instead of failing silently.
        settings.setSupportMultipleWindows(false)
        settings.javaScriptCanOpenWindowsAutomatically = true
        CookieManager.getInstance().setAcceptCookie(true)
        CookieManager.getInstance().setAcceptThirdPartyCookies(web, true)
        setDesktop(params["desktop"] != false)
        // While Covey keys type into the page, fields ask the browser not to raise Android's
        // keyboard. Chromium keeps the input session, so Covey keys and hardware keys still type.
        web.addJavascriptInterface(object {
            @JavascriptInterface
            fun active(): Boolean = coveyKeyboard

            /** The page moved focus into or out of a field (called on a WebView thread). */
            @JavascriptInterface
            fun focusChanged(inField: Boolean) {
                web.post {
                    fieldFocused = inField
                    editorRetries = if (inField) EDITOR_RETRIES else 0
                    if (!coveyKeyboard) return@post
                    web.removeCallbacks(refreshEditor)
                    scheduleEditorRefresh(FOCUS_SETTLE_DELAY)
                }
            }
        }, "CoveyKeyboard")
        // Point at an element (agent chat feedback): the picker script reports the user's tap.
        web.addJavascriptInterface(object {
            @JavascriptInterface
            fun picked(json: String) {
                if (json.length <= 16_384) TerminalBrowser.event("picked", json)
            }
        }, "CoveyPick")
        // Lets a CDP client map a devtools page target to its Covey tab; kept across navigations.
        web.addJavascriptInterface(object {
            @JavascriptInterface
            fun id(): String = tabId
        }, "__coveyTab")
        val documentStart = WebViewFeature.isFeatureSupported(WebViewFeature.DOCUMENT_START_SCRIPT)
        if (documentStart) WebViewCompat.addDocumentStartJavaScript(web, IME_HINT_SCRIPT, setOf("*"))
        web.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                val scheme = request.url.scheme?.lowercase()
                if (scheme == "http" || scheme == "https" || scheme == "about" || scheme == "data" || scheme == "blob") {
                    return false
                }
                // intent:, mailto:, market: and app links go to the app that handles them.
                return try {
                    context.startActivity(Intent(Intent.ACTION_VIEW, request.url).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                    true
                } catch (_: ActivityNotFoundException) {
                    true
                }
            }

            override fun onPageStarted(view: WebView, url: String?, favicon: Bitmap?) {
                fieldFocused = false
                editorRetries = 0
                updateEditing(false)
                TerminalBrowser.notifyState()
            }

            override fun onPageFinished(view: WebView, url: String?) {
                CookieManager.getInstance().flush()
                if (!documentStart) view.evaluateJavascript(IME_HINT_SCRIPT, null)
                TerminalBrowser.notifyState()
            }

            override fun doUpdateVisitedHistory(view: WebView, url: String?, isReload: Boolean) {
                TerminalBrowser.notifyState()
            }
        }
        web.webChromeClient = object : WebChromeClient() {
            override fun onProgressChanged(view: WebView, newProgress: Int) {
                progress = newProgress
                TerminalBrowser.notifyState()
            }

            override fun onReceivedTitle(view: WebView, title: String?) {
                TerminalBrowser.notifyState()
            }

            /** Keeps the page's recent console lines for feedback to an agent chat. */
            override fun onConsoleMessage(message: ConsoleMessage): Boolean {
                val level = when (message.messageLevel()) {
                    ConsoleMessage.MessageLevel.ERROR -> "error"
                    ConsoleMessage.MessageLevel.WARNING -> "warning"
                    ConsoleMessage.MessageLevel.DEBUG -> "debug"
                    else -> "log"
                }
                synchronized(consoleLines) {
                    consoleLines.add(mapOf(
                        "level" to level,
                        "text" to message.message().take(2000),
                        "source" to (message.sourceId() ?: ""),
                        "line" to message.lineNumber(),
                        "at" to System.currentTimeMillis(),
                    ))
                    while (consoleLines.size > CONSOLE_LINES) consoleLines.removeAt(0)
                }
                return false
            }

            override fun onCreateWindow(view: WebView, isDialog: Boolean, isUserGesture: Boolean, resultMsg: Message): Boolean {
                // Some pages still ask for a window: catch its first URL and open it here.
                val catcher = WebView(view.context)
                catcher.webViewClient = object : WebViewClient() {
                    override fun shouldOverrideUrlLoading(v: WebView, request: WebResourceRequest): Boolean {
                        web.loadUrl(request.url.toString())
                        v.destroy()
                        return true
                    }
                }
                (resultMsg.obj as WebView.WebViewTransport).webView = catcher
                resultMsg.sendToTarget()
                return true
            }
        }
        val start = TerminalBrowser.normalizeUrl(params["url"] as? String ?: "")
        web.loadUrl(start ?: "about:blank")
    }

    private companion object {
        const val CONSOLE_LINES = 200
        const val SHOTS_KEPT = 20
        const val SHOT_MAX_SIDE = 1600

        /**
         * Outlines the element under the finger or pointer and reports the next tap on the page
         * (which the page itself never sees) to [CoveyPick], then removes itself.
         */
        const val PICK_SCRIPT = """
(() => {
  if (window.__coveyPick) window.__coveyPick.stop();
  const box = document.createElement('div');
  box.style.cssText = 'position:fixed;z-index:2147483647;pointer-events:none;border:2px solid #2dd4bf;' +
    'background:rgba(45,212,191,.15);border-radius:3px;transition:all .06s;display:none';
  document.documentElement.appendChild(box);
  const show = (el) => {
    if (!el || !el.getBoundingClientRect) return;
    const r = el.getBoundingClientRect();
    Object.assign(box.style, {display:'block', left:r.left+'px', top:r.top+'px', width:r.width+'px', height:r.height+'px'});
  };
  const css = (s) => (window.CSS && CSS.escape) ? CSS.escape(s) : s.replace(/[^a-zA-Z0-9_-]/g, '\\$&');
  const selector = (el) => {
    const parts = [];
    for (let n = el; n && n.nodeType === 1 && parts.length < 5; n = n.parentElement) {
      if (n.id) { parts.unshift('#' + css(n.id)); break; }
      let part = n.localName;
      const cls = [...n.classList].filter((c) => !/^(hover|active|focus)/.test(c)).slice(0, 2);
      if (cls.length) part += '.' + cls.map(css).join('.');
      const p = n.parentElement;
      if (p) {
        const same = [...p.children].filter((c) => c.localName === n.localName);
        if (same.length > 1) part += ':nth-of-type(' + (same.indexOf(n) + 1) + ')';
      }
      parts.unshift(part);
      if (n.localName === 'body') break;
    }
    return parts.join(' > ');
  };
  const target = (e) => {
    const t = e.composedPath ? e.composedPath()[0] : e.target;
    return t && t.nodeType === 1 ? t : t && t.parentElement;
  };
  const move = (e) => show(target(e));
  const block = (e) => { e.preventDefault(); e.stopPropagation(); e.stopImmediatePropagation(); };
  const press = (e) => { block(e); show(target(e)); };
  const blocked = ['click', 'mousedown', 'mouseup', 'touchstart', 'touchend', 'contextmenu'];
  const pick = (e) => {
    block(e);
    const el = target(e);
    if (!el) return;
    show(el);
    const r = el.getBoundingClientRect();
    const html = el.outerHTML || '';
    const report = {
      selector: selector(el),
      tag: el.localName,
      text: (el.innerText || el.value || el.getAttribute('aria-label') || el.getAttribute('alt') || '').trim().replace(/\s+/g, ' ').slice(0, 300),
      html: html.length > 800 ? html.slice(0, 800) + '…' : html,
      rect: {x: Math.round(r.left), y: Math.round(r.top), width: Math.round(r.width), height: Math.round(r.height)},
      url: location.href,
    };
    removeEventListener('pointermove', move, true);
    removeEventListener('pointerdown', press, true);
    removeEventListener('pointerup', pick, true);
    // The tap's own click follows; keep blocking it a moment longer. The outline stays for the
    // screenshot that goes with the pick (Covey removes it), or a few seconds at most.
    setTimeout(stop, 400);
    setTimeout(() => box.remove(), 8000);
    try { CoveyPick.picked(JSON.stringify(report)); } catch (_) {}
  };
  const stop = () => {
    removeEventListener('pointermove', move, true);
    removeEventListener('pointerdown', press, true);
    removeEventListener('pointerup', pick, true);
    for (const t of blocked) removeEventListener(t, block, true);
  };
  addEventListener('pointermove', move, true);
  addEventListener('pointerdown', press, {capture: true, passive: false});
  addEventListener('pointerup', pick, {capture: true, passive: false});
  for (const t of blocked) addEventListener(t, block, {capture: true, passive: false});
  window.__coveyPick = { stop: () => { stop(); box.remove(); window.__coveyPick = null; } };
})();
"""
        const val PICK_CANCEL_SCRIPT = "window.__coveyPick && window.__coveyPick.stop()"

        /** Milliseconds after a tap at which the page's focused editor is checked again. */
        val EDITOR_CHECK_DELAYS = longArrayOf(150, 600, 1500)

        /** Lets a focus change inside the page settle before the editor is checked. */
        const val FOCUS_SETTLE_DELAY = 40L

        /** While a page field has focus but no editor yet, check again this often... */
        const val EDITOR_RETRY_DELAY = 80L

        /** ...this many times (about two seconds). */
        const val EDITOR_RETRIES = 25

        /**
         * Marks the field being tapped or focused with `inputmode="none"` and
         * `virtualkeyboardpolicy="manual"` while Covey keys are active, and restores the page's
         * own values when they are not.
         */
        const val IME_HINT_SCRIPT = """
(() => {
  if (window.__coveyIme) { window.__coveyIme.sync(); return; }
  const saved = new Map();
  const attrs = { inputmode: 'none', virtualkeyboardpolicy: 'manual' };
  const active = () => {
    try { return typeof CoveyKeyboard !== 'undefined' && CoveyKeyboard.active(); } catch (_) { return false; }
  };
  const field = (node) => {
    let el = node && node.nodeType === 1 ? node : node && node.parentElement;
    if (!el || !el.closest) return null;
    return el.closest('input,textarea,[contenteditable]:not([contenteditable="false"])');
  };
  const restore = () => {
    for (const [el, old] of saved) {
      for (const name in attrs) {
        if (old[name] === null) el.removeAttribute(name); else el.setAttribute(name, old[name]);
      }
    }
    saved.clear();
  };
  const mark = (node) => {
    if (!active()) { restore(); return; }
    const el = field(node);
    if (!el || saved.has(el)) return;
    const old = {};
    for (const name in attrs) { old[name] = el.getAttribute(name); el.setAttribute(name, attrs[name]); }
    saved.set(el, old);
  };
  const target = (e) => (e.composedPath ? e.composedPath()[0] : e.target);
  const focusChanged = (inField) => {
    try { if (typeof CoveyKeyboard !== 'undefined') CoveyKeyboard.focusChanged(inField); } catch (_) {}
  };
  document.addEventListener('pointerdown', (e) => mark(target(e)), true);
  document.addEventListener('touchstart', (e) => mark(target(e)), { capture: true, passive: true });
  document.addEventListener('focusin', (e) => {
    mark(target(e));
    if (field(target(e))) focusChanged(true);
  }, true);
  document.addEventListener('focusout', (e) => {
    if (field(target(e)) && !field(e.relatedTarget)) focusChanged(false);
  }, true);
  window.__coveyIme = {
    sync() {
      if (!active()) { restore(); return; }
      let el = document.activeElement;
      while (el && el.shadowRoot && el.shadowRoot.activeElement) el = el.shadowRoot.activeElement;
      mark(el);
    },
  };
  window.__coveyIme.sync();
})();
"""
    }

    /** A desktop Linux Chrome agent (no "; wv") so dashboards and sign-in pages use full layouts. */
    fun setDesktop(enabled: Boolean) {
        desktop = enabled
        val chrome = Regex("Chrome/[0-9.]+").find(mobileAgent)?.value ?: "Chrome/130.0.0.0"
        web.settings.userAgentString = if (enabled) {
            "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) $chrome Safari/537.36"
        } else mobileAgent
        web.settings.useWideViewPort = enabled
        web.settings.loadWithOverviewMode = enabled
        if (web.url != null && web.url != "about:blank") web.reload()
    }

    fun state(): Map<String, Any?> = mapOf(
        "url" to (web.url ?: ""),
        "title" to (web.title ?: ""),
        "can_go_back" to web.canGoBack(),
        "can_go_forward" to web.canGoForward(),
        "progress" to progress,
        "desktop" to desktop,
        "editing" to editing,
    )

    /** A pane shows the page: it uses that pane's activity again. */
    fun show(activity: Context) {
        context.baseContext = activity
        parked = false
    }

    /**
     * Keeps the page running with no pane: it lets go of the activity and keeps a screen-sized
     * layout, so pages see a normal viewport while an agent drives them.
     */
    fun park(app: Context) {
        if (parked && web.parent == null) return
        parked = true
        (web.parent as? ViewGroup)?.removeView(web)
        context.baseContext = app.applicationContext
        updateEditing(false)
        val metrics = app.resources.displayMetrics
        val exactly = View.MeasureSpec.EXACTLY
        web.measure(
            View.MeasureSpec.makeMeasureSpec(metrics.widthPixels, exactly),
            View.MeasureSpec.makeMeasureSpec(metrics.heightPixels, exactly),
        )
        web.layout(0, 0, metrics.widthPixels, metrics.heightPixels)
    }

    /**
     * The page's newest [CONSOLE_LINES] console lines since the last send. Not cleared when a
     * page starts: onPageStarted can arrive after a fast page's first scripts have logged.
     */
    private val consoleLines = ArrayList<Map<String, Any?>>()

    fun console(clear: Boolean): List<Map<String, Any?>> = synchronized(consoleLines) {
        val out = ArrayList(consoleLines)
        if (clear) consoleLines.clear()
        out
    }

    /**
     * Saves what the page shows as a PNG under the app's cache (Termux's `cache`, which agents in
     * Covey's Termux can read), keeping the newest few, and returns its path.
     */
    fun screenshot(app: Context): String {
        val width = web.width.takeIf { it > 0 } ?: app.resources.displayMetrics.widthPixels
        val height = web.height.takeIf { it > 0 } ?: app.resources.displayMetrics.heightPixels
        if (web.width <= 0 || web.height <= 0) {
            val exactly = View.MeasureSpec.EXACTLY
            web.measure(View.MeasureSpec.makeMeasureSpec(width, exactly), View.MeasureSpec.makeMeasureSpec(height, exactly))
            web.layout(0, 0, width, height)
        }
        val scale = minOf(1f, SHOT_MAX_SIDE.toFloat() / maxOf(width, height))
        val bitmap = Bitmap.createBitmap(maxOf(1, (width * scale).toInt()), maxOf(1, (height * scale).toInt()), Bitmap.Config.ARGB_8888)
        val canvas = android.graphics.Canvas(bitmap)
        canvas.scale(scale, scale)
        web.draw(canvas)
        val dir = File(app.cacheDir, "browser-shots").apply { mkdirs() }
        dir.listFiles()?.sortedByDescending { it.lastModified() }?.drop(SHOTS_KEPT - 1)?.forEach { it.delete() }
        val stamp = java.text.SimpleDateFormat("yyyyMMdd-HHmmss", java.util.Locale.US).apply {
            timeZone = java.util.TimeZone.getTimeZone("UTC")
        }.format(java.util.Date())
        val file = File(dir, "page-${stamp}Z.png")
        file.outputStream().use { bitmap.compress(Bitmap.CompressFormat.PNG, 100, it) }
        bitmap.recycle()
        // Termux tools see the app's files under /data/data, not /data/user/0.
        return file.absolutePath.replaceFirst(Regex("^/data/user/0/"), "/data/data/")
    }

    /** Starts (or with [cancel] stops) "point at an element": the next tap on the page picks it. */
    fun pick(cancel: Boolean) {
        web.evaluateJavascript(if (cancel) PICK_CANCEL_SCRIPT else PICK_SCRIPT, null)
    }

    fun destroy() {
        CookieManager.getInstance().flush()
        web.stopLoading()
        web.destroy()
    }
}

/**
 * Forwards 127.0.0.1:[port] to this process's WebView devtools socket
 * (`@webview_devtools_remote_<pid>`), so Playwright, Puppeteer or an MCP tool in Covey's Termux
 * can use the browser pane. Loopback ports are open to every app on the phone, so a connection
 * is accepted only when /proc/net/tcp shows that this app's UID (Covey and its Termux) opened
 * it; anything else, or a connection whose owner cannot be read, is refused.
 *
 * The bridge reads each connection's first request head. Paths under `/covey/` it answers
 * itself with JSON and closes (WebView devtools has no `/json/new`, `/json/activate` or
 * `/json/close`): `GET /covey/tabs`, `POST /covey/tabs` `{"url","background"}`,
 * `POST /covey/tabs/{id}/activate`, `POST /covey/tabs/{id}/close` and `POST /covey/layout`
 * `{"mode","tabs","ratio","pane"}`. Anything else is replayed to devtools and piped as is.
 */
class CdpBridge(private val port: Int) {
    @Volatile var running = false
        private set
    @Volatile var error: String? = null
        private set
    @Volatile var refused = 0
        private set
    private var server: ServerSocket? = null
    private val open = Collections.synchronizedSet(mutableSetOf<java.io.Closeable>())

    fun start() {
        val thread = Thread({
            try {
                // IPv4 explicitly: Android's getLoopbackAddress() is ::1, which 127.0.0.1 clients miss.
                ServerSocket(port, 16, InetAddress.getByAddress(byteArrayOf(127, 0, 0, 1))).use { listener ->
                    server = listener
                    running = true
                    error = null
                    TerminalBrowser.log("CDP bridge listening on 127.0.0.1:$port")
                    while (!listener.isClosed) {
                        val client = try { listener.accept() } catch (_: Exception) { break }
                        Thread({ serve(client) }, "covey-cdp-client").apply { isDaemon = true }.start()
                    }
                }
            } catch (e: Exception) {
                error = e.message ?: e.javaClass.simpleName
                TerminalBrowser.log("CDP bridge stopped: $error")
            } finally {
                running = false
            }
        }, "covey-cdp-bridge")
        thread.isDaemon = true
        thread.start()
    }

    fun stop() {
        try { server?.close() } catch (_: Exception) {}
        synchronized(open) {
            open.forEach { try { it.close() } catch (_: Exception) {} }
            open.clear()
        }
    }

    private fun serve(client: Socket) {
        val owner = ownerUid(client.port, port)
        if (owner != Process.myUid()) {
            refused++
            TerminalBrowser.log("CDP connection refused from uid ${owner ?: "unknown"}")
            try { client.close() } catch (_: Exception) {}
            return
        }
        val input = try { client.getInputStream() } catch (_: Exception) { client.close(); return }
        // The first request head decides: Covey's own tab endpoints, or devtools.
        var buffer = ByteArray(4096)
        var length = 0
        var end = -1
        try {
            client.soTimeout = HEAD_TIMEOUT_MS
            while (end < 0 && length < BrowserHttp.MAX_HEAD) {
                if (length == buffer.size) buffer = buffer.copyOf(minOf(buffer.size * 2, BrowserHttp.MAX_HEAD))
                val n = input.read(buffer, length, buffer.size - length)
                if (n < 0) break
                length += n
                end = BrowserHttp.headEnd(buffer, length)
            }
            client.soTimeout = 0
        } catch (_: Exception) {
            try { client.close() } catch (_: Exception) {}
            return
        }
        if (length == 0) {
            try { client.close() } catch (_: Exception) {}
            return
        }
        val head = if (end > 0) BrowserHttp.parseHead(String(buffer, 0, end - 4, Charsets.ISO_8859_1)) else null
        if (head != null && BrowserHttp.isCovey(head.path)) {
            answer(client, head, buffer.copyOfRange(end, length), input)
            return
        }
        // An agent may connect before anyone opened the pane: start the page for it.
        if (!TerminalBrowser.ensurePage()) {
            TerminalBrowser.log("CDP connection closed: no page could be started")
            try { client.close() } catch (_: Exception) {}
            return
        }
        // A new page's devtools socket appears shortly after the WebView is created.
        var found: LocalSocket? = null
        var lastError: Exception? = null
        for (attempt in 0 until 15) {
            val socket = LocalSocket()
            try {
                socket.connect(LocalSocketAddress("webview_devtools_remote_${Process.myPid()}", LocalSocketAddress.Namespace.ABSTRACT))
                found = socket
                break
            } catch (e: Exception) {
                lastError = e
                try { socket.close() } catch (_: Exception) {}
                Thread.sleep(200)
            }
        }
        val devtools = found ?: run {
            TerminalBrowser.log("WebView devtools socket unavailable: ${lastError?.message}")
            try { client.close() } catch (_: Exception) {}
            return
        }
        try {
            devtools.outputStream.write(buffer, 0, length)
            devtools.outputStream.flush()
        } catch (_: Exception) {
            try { client.close() } catch (_: Exception) {}
            try { devtools.close() } catch (_: Exception) {}
            return
        }
        open.add(client)
        open.add(devtools)
        val closeBoth = {
            try { client.close() } catch (_: Exception) {}
            try { devtools.close() } catch (_: Exception) {}
            open.remove(client)
            open.remove(devtools)
        }
        // Streams are taken here: once one side ends, the other thread may find the socket closed.
        val (fromDevtools, toClient, toDevtools) = try {
            Triple(devtools.inputStream, client.getOutputStream(), devtools.outputStream)
        } catch (_: Exception) {
            closeBoth()
            return
        }
        val upstream = Thread({
            pump(input, toDevtools)
            try { devtools.shutdownOutput() } catch (_: Exception) { closeBoth() }
        }, "covey-cdp-up").apply { isDaemon = true }
        upstream.start()
        pump(fromDevtools, toClient)
        closeBoth()
    }

    /** Answers a `/covey/` request with JSON and closes the connection. */
    private fun answer(client: Socket, head: BrowserHttp.Head, early: ByteArray, input: InputStream) {
        try {
            val (status, out) = if (head.contentLength > BrowserHttp.MAX_BODY) {
                413 to mapOf("code" to "too_large", "message" to "The request body is too large")
            } else {
                val body = ByteArray(head.contentLength)
                val have = minOf(early.size, body.size)
                System.arraycopy(early, 0, body, 0, have)
                var read = have
                client.soTimeout = HEAD_TIMEOUT_MS
                while (read < body.size) {
                    val n = input.read(body, read, body.size - read)
                    if (n < 0) break
                    read += n
                }
                val parsed = try {
                    parseJson(String(body, 0, read, Charsets.UTF_8))
                } catch (_: Exception) {
                    null
                }
                val route = BrowserHttp.route(head.method, head.path)
                when {
                    parsed == null -> 400 to mapOf("code" to "bad_json", "message" to "The body must be a JSON object")
                    route.action == "method" -> 405 to mapOf("code" to "method", "message" to "${head.method} is not allowed on ${head.path}")
                    route.action == "not_found" -> 404 to mapOf("code" to "not_found", "message" to "No such endpoint: ${head.path}")
                    else -> TerminalBrowser.handle(route, parsed)
                }
            }
            client.getOutputStream().apply {
                write(BrowserHttp.response(status, BrowserHttp.json(out)))
                flush()
            }
        } catch (e: Exception) {
            TerminalBrowser.log("Browser request ${head.method} ${head.path} failed: ${e.message}")
        } finally {
            try { client.close() } catch (_: Exception) {}
        }
    }

    /** A request body as a map (empty for no body); null when it is not a JSON object. */
    @Suppress("UNCHECKED_CAST")
    private fun parseJson(text: String): Map<String, Any?>? {
        if (text.isBlank()) return emptyMap()
        val value = org.json.JSONTokener(text).nextValue()
        return if (value is org.json.JSONObject) plain(value) as Map<String, Any?> else null
    }

    @Suppress("UNCHECKED_CAST")
    private fun plain(value: Any?): Any? = when (value) {
        org.json.JSONObject.NULL, null -> null
        is org.json.JSONObject -> value.keys().asSequence().associateWith { plain(value.opt(it)) }
        is org.json.JSONArray -> (0 until value.length()).map { plain(value.opt(it)) }
        else -> value
    }

    private fun pump(from: InputStream, to: OutputStream) {
        val buffer = ByteArray(32 * 1024)
        try {
            while (true) {
                val n = from.read(buffer)
                if (n < 0) break
                to.write(buffer, 0, n)
                to.flush()
            }
        } catch (_: Exception) {
        }
    }

    companion object {
        /** How long a client may take to send its request head (and a `/covey/` body). */
        const val HEAD_TIMEOUT_MS = 15_000

        /** UID that owns the loopback connection from [clientPort] to [serverPort], from /proc/net. */
        fun ownerUid(clientPort: Int, serverPort: Int): Int? {
            for (path in listOf("/proc/net/tcp", "/proc/net/tcp6")) {
                val lines = try { File(path).readLines() } catch (_: Exception) { continue }
                ownerUidIn(lines, clientPort, serverPort)?.let { return it }
            }
            return null
        }

        fun ownerUidIn(lines: List<String>, clientPort: Int, serverPort: Int): Int? {
            for (line in lines.drop(1)) {
                val fields = line.trim().split(Regex("\\s+"))
                if (fields.size < 8) continue
                val local = fields[1].substringAfterLast(':').toIntOrNull(16) ?: continue
                val remote = fields[2].substringAfterLast(':').toIntOrNull(16) ?: continue
                if (local == clientPort && remote == serverPort) return fields[7].toIntOrNull()
            }
            return null
        }
    }
}
