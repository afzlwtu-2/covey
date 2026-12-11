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
 * The terminal's browser: one WebView page that the user can watch, hide or use in the pane
 * above a local terminal tab, and that CLI agents in Covey's Termux can drive over the Chrome
 * DevTools Protocol through [CdpBridge].
 *
 * Without agent control the page lives only while the pane is open. With agent control on, the
 * bridge listens whenever Covey runs, an agent's first connection starts the page with no pane
 * (headless, at screen size), and the page outlives the pane until the user closes it, so
 * opening the pane shows what the agent is doing.
 */
object TerminalBrowser {
    const val VIEW_TYPE = "dev.covey/terminal_browser"
    private const val TAG = "CoveyBrowser"
    private const val PREFS = "covey-settings"

    private var channel: MethodChannel? = null
    private var appContext: Context? = null

    /** The page, in the pane or running without it. */
    @Volatile private var view: BrowserPlatformView? = null

    /** The page while a pane shows it. */
    private var attached: BrowserPlatformView? = null

    /**
     * The panes showing the page, newest last: the terminal's and an agent chat's can both be
     * built at once. The newest one holds the page; when it goes, the one before takes it back.
     */
    private val panes = ArrayList<BrowserPane>()
    @Volatile private var cdpWanted = false
    private var bridge: CdpBridge? = null

    fun register(context: Context, messenger: BinaryMessenger, registry: io.flutter.plugin.platform.PlatformViewRegistry) {
        appContext = context.applicationContext
        cdpWanted = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getBoolean("terminal_browser_cdp", false)
        val methods = MethodChannel(messenger, "dev.covey/terminal_browser")
        channel = methods
        registry.registerViewFactory(VIEW_TYPE, object : PlatformViewFactory(StandardMessageCodec.INSTANCE) {
            override fun create(context: Context, viewId: Int, args: Any?): PlatformView {
                @Suppress("UNCHECKED_CAST")
                val params = args as? Map<String, Any?> ?: emptyMap()
                val page = view?.also { it.attach(context, params) }
                    ?: BrowserPlatformView(MutableContextWrapper(context), params).also { view = it }
                attached = page
                val pane = BrowserPane(page)
                panes.add(pane)
                pane.adopt()
                emit(page.state())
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
                    view?.useCoveyKeyboard(call.argument<Boolean>("covey") == true)
                    result.success(null)
                }
                "state" -> result.success(view?.state() ?: emptyMap<String, Any?>())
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
                    result.success(view?.state())
                }
                "openExternal" -> result.success(openExternal(call.argument<String>("url").orEmpty()))
                "cdp" -> {
                    call.argument<Boolean>("enabled")?.let {
                        cdpWanted = it
                        syncBridge()
                        // Agent control off: a page no pane shows has no one left to use it.
                        if (!it && attached == null) destroyPage()
                    }
                    result.success(cdpStatus())
                }
                // The user closed the pane: the page ends even if an agent was using it.
                "close" -> { destroyPage(); result.success(null) }
                else -> result.notImplemented()
            }
        }
        syncBridge()
        view?.let { emit(it.state()) }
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

    internal fun emit(state: Map<String, Any?>) {
        Handler(Looper.getMainLooper()).post { channel?.invokeMethod("state", state) }
    }

    internal fun isAttached(page: BrowserPlatformView) = attached === page

    /** [pane] went away: the pane before it takes the page back, if one is still built. */
    internal fun released(pane: BrowserPane, page: BrowserPlatformView) {
        val wasTop = panes.lastOrNull() === pane
        panes.remove(pane)
        if (!wasTop) return
        val previous = panes.lastOrNull()
        if (previous != null && view === page) {
            previous.adopt()
            emit(page.state())
            return
        }
        detached(page)
    }

    /** Events from the page (an element the user picked) for the Flutter side. */
    internal fun event(name: String, value: Any?) {
        Handler(Looper.getMainLooper()).post { channel?.invokeMethod(name, value) }
    }

    /** The pane let go of [page]: it keeps running for agents, or ends without agent control. */
    internal fun detached(page: BrowserPlatformView) {
        if (attached === page) attached = null
        if (view !== page) return
        if (!cdpWanted) {
            destroyPage()
            return
        }
        page.park(appContext ?: page.context)
        emit(page.state())
    }

    private fun destroyPage() {
        val page = view ?: return
        view = null
        panes.clear()
        if (attached === page) attached = null
        page.destroy()
        emit(mapOf("closed" to true))
    }

    /**
     * Makes sure a page exists for an agent's CDP connection, starting one with no pane if
     * needed. Called on a bridge thread; true once a page exists.
     */
    internal fun ensurePage(): Boolean {
        if (view != null) return true
        val context = appContext ?: return false
        val done = CountDownLatch(1)
        Handler(Looper.getMainLooper()).post {
            try {
                if (view == null && cdpWanted) {
                    val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                    val page = BrowserPlatformView(MutableContextWrapper(context), mapOf(
                        "url" to prefs.getString("terminal_browser_url", ""),
                        "desktop" to prefs.getBoolean("terminal_browser_desktop", true),
                    ))
                    page.park(context)
                    view = page
                    log("Page started without the pane for an agent")
                    emit(page.state())
                }
            } catch (e: Exception) {
                log("Could not start the page for an agent: ${e.message}")
            } finally {
                done.countDown()
            }
        }
        done.await(5, TimeUnit.SECONDS)
        return view != null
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

    const val CDP_PORT = 9222
    internal fun log(message: String) = Log.i(TAG, message)
}

/**
 * A pane's hold on the page: its own frame, which the page moves into when this pane is the
 * newest; disposing the pane hands the page to the pane before it, or back to [TerminalBrowser].
 */
internal class BrowserPane(private val page: BrowserPlatformView) : PlatformView {
    private val frame = FrameLayout(page.context)

    /** Moves the page into this pane's frame. */
    fun adopt() {
        if (page.web.parent === frame) return
        (page.web.parent as? ViewGroup)?.removeView(page.web)
        frame.addView(page.web, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
    }

    override fun getView(): View = frame

    override fun dispose() {
        if (page.web.parent === frame) frame.removeView(page.web)
        TerminalBrowser.released(this, page)
    }
}

@SuppressLint("SetJavaScriptEnabled")
class BrowserPlatformView(context: MutableContextWrapper, params: Map<String, Any?>) {
    val context: MutableContextWrapper = context
    @Volatile private var coveyKeyboard = params["covey_keyboard"] != false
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
    private var desktop = true
    private var progress = 100

    private fun updateEditing(value: Boolean) {
        // Always report an active editor: the Flutter side may have dropped its editing state
        // (Back hides the keys) while this side still has the same field.
        if (editing == value && !value) return
        editing = value
        if (!value) inputConnection = null
        TerminalBrowser.emit(state())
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
                TerminalBrowser.emit(state())
            }

            override fun onPageFinished(view: WebView, url: String?) {
                CookieManager.getInstance().flush()
                if (!documentStart) view.evaluateJavascript(IME_HINT_SCRIPT, null)
                TerminalBrowser.emit(state())
            }

            override fun doUpdateVisitedHistory(view: WebView, url: String?, isReload: Boolean) {
                TerminalBrowser.emit(state())
            }
        }
        web.webChromeClient = object : WebChromeClient() {
            override fun onProgressChanged(view: WebView, newProgress: Int) {
                progress = newProgress
                TerminalBrowser.emit(state())
            }

            override fun onReceivedTitle(view: WebView, title: String?) {
                TerminalBrowser.emit(state())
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
        "attached" to TerminalBrowser.isAttached(this),
    )

    /** Shows the page in a pane again, with the pane's keyboard and agent choices. */
    fun attach(activity: Context, params: Map<String, Any?>) {
        context.baseContext = activity
        useCoveyKeyboard(params["covey_keyboard"] != false)
        val wantDesktop = params["desktop"] != false
        if (wantDesktop != desktop) setDesktop(wantDesktop)
    }

    /**
     * Keeps the page running with no pane: it lets go of the activity and keeps a screen-sized
     * layout, so pages see a normal viewport while an agent drives them.
     */
    fun park(app: Context) {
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
        open.add(client)
        open.add(devtools)
        val closeBoth = {
            try { client.close() } catch (_: Exception) {}
            try { devtools.close() } catch (_: Exception) {}
            open.remove(client)
            open.remove(devtools)
        }
        val upstream = Thread({
            pump(client.getInputStream(), devtools.outputStream)
            try { devtools.shutdownOutput() } catch (_: Exception) { closeBoth() }
        }, "covey-cdp-up").apply { isDaemon = true }
        upstream.start()
        pump(devtools.inputStream, client.getOutputStream())
        closeBoth()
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
