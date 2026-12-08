package com.afzaltahir.covey

import android.annotation.SuppressLint
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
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
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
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

/**
 * The terminal's browser pane: one WebView beside the Termux terminal that the user can watch,
 * hide or use, and that CLI agents in Covey's Termux can drive over the Chrome DevTools
 * Protocol through [CdpBridge]. It exists only while the pane is open.
 */
object TerminalBrowser {
    const val VIEW_TYPE = "dev.covey/terminal_browser"
    private const val TAG = "CoveyBrowser"

    private var channel: MethodChannel? = null
    private var view: BrowserPlatformView? = null
    private var cdpWanted = false
    private var bridge: CdpBridge? = null

    fun register(messenger: BinaryMessenger, registry: io.flutter.plugin.platform.PlatformViewRegistry) {
        val methods = MethodChannel(messenger, "dev.covey/terminal_browser")
        channel = methods
        registry.registerViewFactory(VIEW_TYPE, object : PlatformViewFactory(StandardMessageCodec.INSTANCE) {
            override fun create(context: Context, viewId: Int, args: Any?): PlatformView {
                @Suppress("UNCHECKED_CAST")
                val params = args as? Map<String, Any?> ?: emptyMap()
                view?.dispose()
                return BrowserPlatformView(context, params).also {
                    view = it
                    syncBridge()
                }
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
                "desktop" -> {
                    view?.setDesktop(call.argument<Boolean>("enabled") != false)
                    result.success(view?.state())
                }
                "openExternal" -> result.success(openExternal(call.argument<String>("url").orEmpty()))
                "cdp" -> {
                    call.argument<Boolean>("enabled")?.let { cdpWanted = it; syncBridge() }
                    result.success(cdpStatus())
                }
                else -> result.notImplemented()
            }
        }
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

    internal fun closed(closing: BrowserPlatformView) {
        if (view === closing) {
            view = null
            syncBridge()
        }
    }

    /** Devtools and the bridge run only while the pane exists and the user turned CDP on. */
    @Synchronized
    private fun syncBridge() {
        val want = cdpWanted && view != null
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

@SuppressLint("SetJavaScriptEnabled")
class BrowserPlatformView(context: Context, params: Map<String, Any?>) : PlatformView {
    val context: Context = context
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

    override fun getView(): View = web

    override fun dispose() {
        CookieManager.getInstance().flush()
        web.stopLoading()
        web.destroy()
        TerminalBrowser.closed(this)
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
        val devtools = LocalSocket()
        try {
            devtools.connect(LocalSocketAddress("webview_devtools_remote_${Process.myPid()}", LocalSocketAddress.Namespace.ABSTRACT))
        } catch (e: Exception) {
            TerminalBrowser.log("WebView devtools socket unavailable: ${e.message}")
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
