package dev.vandra.android

import android.Manifest
import android.app.AlertDialog
import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.content.pm.PackageManager
import android.graphics.Color
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.SystemClock
import android.provider.Settings
import android.text.InputType
import android.view.Gravity
import android.view.MenuItem
import android.view.View
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.view.ViewGroup.LayoutParams.WRAP_CONTENT
import android.view.WindowInsets
import android.view.WindowInsetsController
import android.webkit.PermissionRequest
import android.webkit.RenderProcessGoneDetail
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toolbar
import androidx.activity.ComponentActivity
import androidx.activity.OnBackPressedCallback
import androidx.activity.result.contract.ActivityResultContracts
import androidx.webkit.JavaScriptReplyProxy
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import java.io.ByteArrayInputStream
import java.io.IOException

class MainActivity : ComponentActivity() {
    private lateinit var root: LinearLayout
    private lateinit var bar: Toolbar
    private lateinit var frame: FrameLayout
    private lateinit var message: TextView
    private lateinit var pair: MenuItem
    private var web: WebView? = null
    private var reloaded = 0L
    private var picking: ValueCallback<Array<Uri>>? = null
    private var asking: PermissionRequest? = null
    // The page's way to hear back, and what it asked to be told of Nodes
    // on the local network: looked for while the app shows.
    private var reply: JavaScriptReplyProxy? = null
    private lateinit var fileDownloads: FileDownloads
    private var discovering = false
    private var discovery: LanDiscovery? = null

    private var startedVersionCode = 0L
    private val installPermission = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) {
        AppUpdate.permissionResult(applicationContext)
    }
    private val scanner = registerForActivityResult(ScanContract()) { result ->
        result.contents?.let(::accept)
    }
    private val picker = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        picking?.onReceiveValue(WebChromeClient.FileChooserParams.parseResult(result.resultCode, result.data))
        picking = null
    }
    private val devices = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        answerMedia()
    }

    override fun onCreate(saved: Bundle?) {
        super.onCreate(saved)
        startedVersionCode = packageManager.getPackageInfo(packageName, 0).longVersionCode
        fileDownloads = FileDownloads.get(this)
        layOut()
        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                val web = web
                if (web != null && web.canGoBack()) return web.goBack()
                isEnabled = false
                onBackPressedDispatcher.onBackPressed()
                isEnabled = true
            }
        })
        if (!bundled("web/index.html")) {
            return failed("The bundled web client is missing. Rebuild and reinstall Vandra.")
        }
        val webView = WebViewCompat.getCurrentWebViewPackage(this)?.versionName
        if (!WebViewVersion.enough(webView)) {
            return failed(
                "Update Android System WebView, then reopen Vandra. " +
                    "It needs version ${WebViewVersion.LEAST} or later; this device has ${webView ?: "none"}.",
            )
        }
        if (applicationInfo.flags and ApplicationInfo.FLAG_DEBUGGABLE != 0) {
            WebView.setWebContentsDebuggingEnabled(true)
        }
        open(linkIn(intent) ?: saved?.getString(PAGE)?.takeIf(::local) ?: LocalOrigin.URL)
        if (intent?.action == SCAN) scan()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        if (intent.action == SCAN) scan()
        linkIn(intent)?.let(::open)
    }

    // linkIn is the page's address for the vandra:// link intent opens.
    private fun linkIn(intent: Intent?): String? =
        intent?.takeIf { it.action == Intent.ACTION_VIEW }?.dataString?.let(OpenRoute::of)

    override fun onSaveInstanceState(state: Bundle) {
        super.onSaveInstanceState(state)
        web?.url?.takeIf(::local)?.let { state.putString(PAGE, it) }
    }

    override fun onResume() {
        super.onResume()
        val installed = packageManager.getPackageInfo(packageName, 0).longVersionCode
        if (needsRestart(startedVersionCode, installed)) {
            startActivity(freshTask())
            android.os.Process.killProcess(android.os.Process.myPid())
            return
        }
        if (Build.VERSION.SDK_INT >= 34) AppUpdate.resume(this)
    }

    override fun onPause() {
        AppUpdate.pause(this)
        super.onPause()
    }

    internal fun requestInstallPermission() {
        installPermission.launch(Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:$packageName")))
    }

    internal fun reportUpdate(json: String) {
        reply?.postMessage(json)
    }

    override fun onStart() {
        super.onStart()
        if (discovering) discover()
    }

    override fun onStop() {
        stopDiscovery()
        super.onStop()
    }

    override fun onDestroy() {
        fileDownloads.clear()
        stopDiscovery()
        web?.destroy()
        web = null
        super.onDestroy()
    }

    private fun layOut() {
        bar = Toolbar(this).apply { title = "Vandra" }
        val menu = bar.menu.addSubMenu("Pair")
        pair = menu.item.apply {
            setShowAsAction(MenuItem.SHOW_AS_ACTION_ALWAYS)
            isEnabled = false
        }
        menu.add("Scan QR code").setOnMenuItemClickListener { scan(); true }
        menu.add("Paste link").setOnMenuItemClickListener { paste(); true }
        frame = FrameLayout(this)
        message = TextView(this).apply {
            gravity = Gravity.CENTER
            setPadding(48, 48, 48, 48)
            visibility = View.GONE
        }
        frame.addView(message, FrameLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT, Gravity.CENTER))
        root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            addView(bar, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
            addView(frame, LinearLayout.LayoutParams(MATCH_PARENT, 0, 1f))
        }
        // The page keeps clear of the bars, the cutout and the keyboard;
        // what shows behind them takes its colour.
        root.setOnApplyWindowInsetsListener { view, insets ->
            val i = insets.getInsets(
                WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout() or WindowInsets.Type.ime(),
            )
            view.setPadding(i.left, i.top, i.right, i.bottom)
            WindowInsets.CONSUMED
        }
        setContentView(root)
    }

    private fun open(url: String) {
        message.visibility = View.GONE
        bar.visibility = View.VISIBLE
        // A fresh view makes pairing by the fragment a single page load.
        forgetPage()
        web?.let {
            frame.removeView(it)
            it.destroy()
        }
        val web = WebView(this)
        web.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            mediaPlaybackRequiresUserGesture = false
            allowFileAccess = false
            allowContentAccess = false
            setSupportMultipleWindows(false)
        }
        val ours = setOf(LocalOrigin.ORIGIN)
        if (WebViewFeature.isFeatureSupported(WebViewFeature.WEB_MESSAGE_LISTENER)) {
            WebViewCompat.addWebMessageListener(web, "vandraShell", ours) { from, body, _, mainFrame, proxy ->
                if (!mainFrame || from !== this.web) return@addWebMessageListener
                reply = proxy
                body.data?.let { data ->
                    if (!fileDownloads.receive(data) { proxy.postMessage(it) }) {
                        ShellMessage.parse(data)?.let(::told)
                    }
                }
            }
        }
        if (WebViewFeature.isFeatureSupported(WebViewFeature.DOCUMENT_START_SCRIPT)) {
            WebViewCompat.addDocumentStartJavaScript(web, edgeColor, ours)
            WebViewCompat.addDocumentStartJavaScript(web, DeviceName.script(deviceName()), ours)
            if (Build.VERSION.SDK_INT >= 34) {
                val info = packageManager.getPackageInfo(packageName, 0)
                WebViewCompat.addDocumentStartJavaScript(
                    web,
                    AppUpdate.script(info.versionName ?: "dev", info.longVersionCode),
                    ours,
                )
            }
        }
        web.webViewClient = Client()
        web.webChromeClient = Chrome()
        frame.addView(web, 0, FrameLayout.LayoutParams(MATCH_PARENT, MATCH_PARENT))
        this.web = web
        pair.isEnabled = true
        web.loadUrl(url)
    }

    private fun failed(text: String) {
        forgetPage()
        web?.let {
            frame.removeView(it)
            it.destroy()
        }
        web = null
        bar.visibility = View.VISIBLE
        pair.isEnabled = false
        message.text = "Vandra could not start\n\n$text"
        message.visibility = View.VISIBLE
    }

    private fun told(m: ShellMessage) = when (m) {
        is ShellMessage.View -> bar.visibility = if (m.workspace) View.GONE else View.VISIBLE
        is ShellMessage.Color -> paint(Color.rgb(m.rgb shr 16 and 0xff, m.rgb shr 8 and 0xff, m.rgb and 0xff))
        is ShellMessage.Pair -> if (m.scan) scan() else paste()
        is ShellMessage.Discover -> {
            discovering = m.on
            if (m.on) discover() else stopDiscovery()
        }
        is ShellMessage.App -> {
            if (m.install) AppUpdate.install(applicationContext) else AppUpdate.check(applicationContext)
        }
    }

    private fun deviceName() = DeviceName.of(
        Settings.Global.getString(contentResolver, Settings.Global.DEVICE_NAME),
        Build.MANUFACTURER,
        Build.MODEL,
    )

    private fun discover() {
        stopDiscovery()
        discovery = LanDiscovery(this) { nodes -> reply?.postMessage(FoundNode.json(nodes)) }.also { it.start() }
    }

    // forgetPage drops what the page asked for, before it goes.
    private fun forgetPage() {
        fileDownloads.clear()
        stopDiscovery()
        discovering = false
        reply = null
    }

    private fun stopDiscovery() {
        discovery?.stop()
        discovery = null
    }

    private fun paint(color: Int) {
        root.setBackgroundColor(color)
        web?.setBackgroundColor(color)
        val light = Color.luminance(color) > 0.5f
        val bars = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS or
            WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS
        window.insetsController?.setSystemBarsAppearance(if (light) bars else 0, bars)
    }

    private fun scan() {
        if (web == null) return
        scanner.launch(
            ScanOptions()
                .setDesiredBarcodeFormats(ScanOptions.QR_CODE)
                .setPrompt("")
                .setBeepEnabled(false)
                .setOrientationLocked(false),
        )
    }

    private fun paste() {
        val field = EditText(this).apply {
            hint = "https://…"
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI or
                InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
            importantForAutofill = View.IMPORTANT_FOR_AUTOFILL_NO
        }
        val box = FrameLayout(this).apply {
            setPadding(48, 16, 48, 0)
            addView(field)
        }
        AlertDialog.Builder(this)
            .setTitle("Pair with a Node")
            .setMessage("Paste an invite link from Vandra on your computer.")
            .setView(box)
            .setNegativeButton("Cancel", null)
            .setPositiveButton("Pair") { _, _ -> accept(field.text.toString()) }
            .show()
    }

    // accept hands a scanned or pasted link to the page, which says
    // whether it is one to pair by.
    private fun accept(text: String) {
        OpenRoute.of(text.trim())?.let(::open)
    }

    // answerMedia gives the page what of the microphone and camera it
    // asked for that the system lets the app have.
    private fun answerMedia() {
        val request = asking ?: return
        asking = null
        val given = request.resources.filter {
            (it == PermissionRequest.RESOURCE_AUDIO_CAPTURE && has(Manifest.permission.RECORD_AUDIO)) ||
                (it == PermissionRequest.RESOURCE_VIDEO_CAPTURE && has(Manifest.permission.CAMERA))
        }
        if (given.isEmpty()) request.deny() else request.grant(given.toTypedArray())
    }

    private fun has(permission: String) = checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED

    private fun bundled(path: String) = try {
        assets.open(path).close()
        true
    } catch (_: IOException) {
        false
    }

    private fun local(url: String) = Uri.parse(url).let(::isLocal)

    private fun isLocal(uri: Uri) =
        uri.scheme == LocalOrigin.SCHEME && uri.host == LocalOrigin.HOST && uri.port == LocalOrigin.PORT

    // serve answers the page's own requests from the bundled web client.
    private fun serve(request: WebResourceRequest): WebResourceResponse? {
        val url = request.url
        if (!isLocal(url)) return null
        val empty = { status: Int, reason: String, headers: Map<String, String> ->
            WebResourceResponse("text/plain", "utf-8", status, reason, headers, ByteArrayInputStream(ByteArray(0)))
        }
        if (request.method != "GET" && request.method != "HEAD") {
            return empty(405, "Method Not Allowed", mapOf("Allow" to "GET, HEAD"))
        }
        val target = (url.encodedPath ?: "/") + (url.encodedQuery?.let { "?$it" } ?: "")
        if (WebPath.resolve(target) == null) return empty(400, "Bad Request", emptyMap())
        val file = WebPath.file(target) { bundled("web/$it") } ?: return empty(404, "Not Found", emptyMap())
        val stream = try {
            assets.open("web/$file")
        } catch (_: IOException) {
            return empty(404, "Not Found", emptyMap())
        }
        val (type, charset) = ContentType.forFile(file)
        val headers = if (file == "index.html") mapOf("Cache-Control" to "no-cache") else emptyMap()
        return WebResourceResponse(type, charset, 200, "OK", headers, stream)
    }

    private inner class Client : WebViewClient() {
        override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest) = serve(request)

        override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
            val url = request.url
            if (isLocal(url)) return false
            if (request.isForMainFrame && url.scheme in setOf("http", "https", "mailto")) {
                try {
                    startActivity(Intent(Intent.ACTION_VIEW, url))
                } catch (_: ActivityNotFoundException) {
                }
            }
            return true
        }

        override fun onPageStarted(view: WebView, url: String?, favicon: android.graphics.Bitmap?) {
            if (view === web) {
                fileDownloads.clear()
                bar.visibility = View.VISIBLE
            }
        }

        // Android ends a page's process to free memory, leaving the view
        // blank: the page it showed is loaded again, but not over and over.
        override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
            if (view !== web) return true
            val page = view.url?.takeIf(::local) ?: LocalOrigin.URL
            frame.removeView(view)
            view.destroy()
            web = null
            val now = SystemClock.elapsedRealtime()
            if (now - reloaded < 10_000) {
                failed("Its page stopped. Close and reopen Vandra.")
            } else {
                reloaded = now
                open(page)
            }
            return true
        }
    }

    private inner class Chrome : WebChromeClient() {
        // The page asks for the microphone or camera only once a person
        // chose to give them to a page beside a conversation; others never.
        override fun onPermissionRequest(request: PermissionRequest) {
            if (!isLocal(request.origin)) return request.deny()
            val wanted = request.resources.mapNotNull {
                when (it) {
                    PermissionRequest.RESOURCE_AUDIO_CAPTURE -> Manifest.permission.RECORD_AUDIO
                    PermissionRequest.RESOURCE_VIDEO_CAPTURE -> Manifest.permission.CAMERA
                    else -> null
                }
            }
            if (wanted.isEmpty()) return request.deny()
            asking?.deny()
            asking = request
            val missing = wanted.filterNot(::has)
            if (missing.isEmpty()) answerMedia() else devices.launch(missing.toTypedArray())
        }

        override fun onPermissionRequestCanceled(request: PermissionRequest) {
            if (asking === request) asking = null
        }

        override fun onShowFileChooser(
            view: WebView,
            callback: ValueCallback<Array<Uri>>,
            params: FileChooserParams,
        ): Boolean {
            picking?.onReceiveValue(null)
            picking = callback
            val intent = params.createIntent()
            if (params.mode == FileChooserParams.MODE_OPEN_MULTIPLE) {
                intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true)
            }
            try {
                picker.launch(intent)
            } catch (_: ActivityNotFoundException) {
                picking = null
                callback.onReceiveValue(null)
            }
            return true
        }
    }

    companion object {
        const val SCAN = "dev.vandra.android.SCAN"
        private const val PAGE = "page"

        // edgeColor tells the app the page's theme colour, as the colour
        // to show behind the system bars, whenever it changes.
        private val edgeColor = """
            (() => {
              let last = "";
              const tell = () => {
                const meta = document.querySelector('meta[name="theme-color"]');
                const color = meta && meta.content;
                if (!color || color === last) return;
                last = color;
                const canvas = document.createElement("canvas");
                canvas.width = canvas.height = 1;
                const g = canvas.getContext("2d");
                g.fillStyle = color;
                g.fillRect(0, 0, 1, 1);
                const hex = Array.from(g.getImageData(0, 0, 1, 1).data.slice(0, 3),
                  (v) => v.toString(16).padStart(2, "0")).join("");
                vandraShell.postMessage(JSON.stringify({ kind: "color", color: "#" + hex }));
              };
              new MutationObserver(tell).observe(document, {
                subtree: true, childList: true, attributes: true, attributeFilter: ["content"],
              });
            })();
        """.trimIndent()
    }
}
