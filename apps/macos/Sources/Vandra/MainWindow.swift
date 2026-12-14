import AppKit
import WebKit

/// MainWindow shows the Node's UI. Links elsewhere open in the browser.
final class MainWindow: NSObject, WKNavigationDelegate, WKUIDelegate {
    let window: NSWindow
    let web: WindowWebView
    let bridge = Bridge()
    let notifier = Notifier()
    let downloads = Downloads()
    private var readyKey: AppKey?
    private var nodeWaiter: ((Any?, String?) -> Void)?
    private var backdrop: NSKeyValueObservation?
    private var reloaded = Date.distantPast

    override init() {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .default()
        // Without it requestFullscreen is missing: a video's full screen
        // button does nothing.
        config.preferences.isElementFullscreenEnabled = true
        config.setURLSchemeHandler(
            WebFiles(root: Bundle.main.resourceURL!.appendingPathComponent("web")), forURLScheme: appScheme)
        web = WindowWebView(frame: .zero, configuration: config)
        window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 1280, height: 820),
            styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
            backing: .buffered, defer: false)
        super.init()
        config.userContentController.addScriptMessageHandler(bridge, contentWorld: .page, name: "vandra")
        bridge.notifier = notifier
        web.navigationDelegate = self
        web.uiDelegate = self
        window.title = "Vandra"
        // No title bar of its own: the page draws one under the window's
        // buttons, in its theme colour, and follows its appearance.
        window.titleVisibility = .hidden
        window.titlebarAppearsTransparent = true
        config.userContentController.addUserScript(
            WKUserScript(source: titlebarScript(), injectionTime: .atDocumentStart, forMainFrameOnly: true))
        bridge.moveWindow = { [weak self] how in self?.move(how) }
        for name in [NSWindow.didResizeNotification, NSWindow.didExitFullScreenNotification] {
            NotificationCenter.default.addObserver(
                forName: name, object: window, queue: .main
            ) { [weak self] _ in self?.placeWindowButtons() }
        }
        for name in [NSWindow.didEnterFullScreenNotification, NSWindow.didExitFullScreenNotification] {
            NotificationCenter.default.addObserver(
                forName: name, object: window, queue: .main
            ) { [weak self] _ in
                guard let self else { return }
                web.evaluateJavaScript(titlebarScript())
            }
        }
        backdrop = web.observe(\.themeColor, options: [.initial, .new]) { [weak self] web, _ in
            self?.window.backgroundColor = web.themeColor ?? web.underPageBackgroundColor
        }
        window.contentView = web
        window.isReleasedWhenClosed = false
        window.minSize = NSSize(width: 360, height: 480)
        window.center()
        window.setFrameAutosaveName("Main")
        placeWindowButtons()
        bridge.setupNode = { [weak self] reply in
            guard let self else { return }
            if readyKey != nil { reply(nil, nil) } else { nodeWaiter = reply }
        }
        bridge.setupOpen = { [weak self] in
            guard let self, let key = readyKey else { return }
            readyKey = nil
            openNode(key)
        }
        notifier.open = { [weak self] in self?.go($0) }
        downloads.log = { [weak self] in self?.bridge.log?.write($0) }
        bridge.saveFile = { [weak self] url, name, reply in
            guard let self else { return reply(nil, "not allowed") }
            downloads.save(url, name: name, in: web, reply: reply)
        }
        bridge.copyFile = { [weak self] url, name, reply in
            guard let self else { return reply(nil, "not allowed") }
            downloads.copy(url, name: name, in: web, reply: reply)
        }
    }

    func open(_ key: AppKey) {
        if bridge.setup != nil {
            readyKey = key
            nodeWaiter?(nil, nil)
            nodeWaiter = nil
            return
        }
        openNode(key)
    }

    func setupFailed(_ message: String) {
        nodeWaiter?(nil, message)
        nodeWaiter = nil
    }

    private func openNode(_ key: AppKey) {
        bridge.setup = nil
        let link = key.url
        bridge.deviceKey = key.deviceKey
        var base = URLComponents()
        base.scheme = link.scheme
        base.host = link.host
        base.port = link.port
        bridge.origin = base.url
        web.load(URLRequest(url: link))
    }

    /// openSetup shows the first launch's page, served by the app itself,
    /// at route if given.
    func openSetup(_ setup: Setup, route: String = "") {
        bridge.setup = setup
        bridge.origin = nil
        bridge.deviceKey = nil
        web.load(URLRequest(url: URL(string: "\(appScheme)://setup/\(route)")!))
    }

    /// go opens route, as a notice clicked asks.
    func go(_ route: String) {
        guard isRoute(route) else { return }
        web.evaluateJavaScript("location.hash = '\(route)'")
        show()
    }

    /// A route a link asked for before the Node's page was there to open it.
    private var pendingRoute: String?

    /// openLink opens the route a vandra:// link goes to, on the Node's
    /// page or the first launch's, once it is loaded if it is not yet.
    func openLink(_ route: String) {
        show()
        guard isPage(web.url), !web.isLoading else {
            pendingRoute = route
            return
        }
        setRoute(route)
    }

    private func setRoute(_ route: String) {
        web.callAsyncJavaScript("location.hash = route", arguments: ["route": route], in: nil, in: .page)
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        guard isPage(webView.url), let route = pendingRoute else { return }
        pendingRoute = nil
        setRoute(route)
    }

    /// The page's titlebar is this tall; the window's buttons are centred in
    /// it, and the page's own begin past them.
    private let titlebarHeight: CGFloat = 40

    private func placeWindowButtons() {
        guard !window.styleMask.contains(.fullScreen),
            let close = window.standardWindowButton(.closeButton),
            let bar = close.superview?.superview
        else { return }
        bar.frame = NSRect(
            x: bar.frame.minX, y: window.frame.height - titlebarHeight,
            width: bar.frame.width, height: titlebarHeight)
        bar.layoutSubtreeIfNeeded()
        // AppKit may offset the buttons' container within the titlebar.
        for kind in [NSWindow.ButtonType.closeButton, .miniaturizeButton, .zoomButton] {
            guard let button = window.standardWindowButton(kind), let parent = button.superview else { continue }
            let y = buttonOriginY(height: button.frame.height, parent: parent, bar: bar)
            button.setFrameOrigin(NSPoint(x: button.frame.minX, y: y))
        }
    }

    /// titlebarScript tells the page where its titlebar's buttons may begin:
    /// past the window's buttons, or at the edge in full screen, where they
    /// are gone.
    private func titlebarScript() -> String {
        let full = window.styleMask.contains(.fullScreen)
        let inset = full ? 0 : (window.standardWindowButton(.zoomButton)?.frame.maxX ?? 0)
        return """
            document.documentElement.style.setProperty('--agent-app-titlebar-inset', '\(Int(inset.rounded()))px');
            document.documentElement.style.setProperty('--agent-app-titlebar-height', '\(Int(titlebarHeight))px');
            """
    }

    /// move drags the window from the mouse press that asked, or zooms it
    /// as the system's double-click setting says.
    private func move(_ how: String) {
        switch how {
        case "drag":
            guard let press = web.lastPress else { return }
            window.performDrag(with: press)
        default:
            switch UserDefaults.standard.string(forKey: "AppleActionOnDoubleClick") {
            case "Minimize": window.performMiniaturize(nil)
            case "None": break
            default: window.performZoom(nil)
            }
        }
    }

    func show() {
        window.makeKeyAndOrderFront(nil)
        placeWindowButtons()
        NSApp.activate()
    }

    /// isPage says whether url is a page a link may open on: the Node's, or
    /// the first launch's.
    private func isPage(_ url: URL?) -> Bool { isNode(url) || url?.scheme == appScheme }

    private func isNode(_ url: URL?) -> Bool {
        guard let url, let origin = bridge.origin else { return false }
        return url.scheme == origin.scheme && url.host == origin.host && url.port == origin.port
    }

    func webView(
        _ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
        decisionHandler: @escaping (WKNavigationActionPolicy) -> Void
    ) {
        let url = action.request.url
        if action.shouldPerformDownload, isNode(url) || ["blob", "data"].contains(url?.scheme ?? "") {
            return decisionHandler(.download)
        }
        if isNode(url) || url?.scheme == "about" || url?.scheme == appScheme
            || action.targetFrame?.isMainFrame == false
        {
            return decisionHandler(.allow)
        }
        if let url, ["http", "https", "mailto"].contains(url.scheme ?? "") { NSWorkspace.shared.open(url) }
        decisionHandler(.cancel)
    }

    /// What the page cannot show, such as a file the Node sends to be
    /// saved, is downloaded.
    func webView(
        _ webView: WKWebView, decidePolicyFor response: WKNavigationResponse,
        decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void
    ) {
        decisionHandler(response.canShowMIMEType ? .allow : .download)
    }

    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
        downloads.save(download)
    }

    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) {
        downloads.save(download)
    }

    /// describePage writes the page's own account of what it shows to the
    /// page's log.
    func describePage() {
        web.evaluateJavaScript("window.vandraPageState?.() ?? 'no state'") { [weak self] result, error in
            self?.bridge.log?.write("state \(result as? String ?? error?.localizedDescription ?? "none")")
        }
    }

    /// The page's process can end on its own, as when it runs out of
    /// memory, leaving the window blank: the page is loaded again, but not
    /// over and over.
    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        let again = Date().timeIntervalSince(reloaded) > 10
        bridge.log?.write(again ? "web process ended; reloading" : "web process ended again")
        guard again else { return }
        reloaded = Date()
        webView.reload()
    }

    func webView(
        _ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
        for action: WKNavigationAction, windowFeatures: WKWindowFeatures
    ) -> WKWebView? {
        if let url = action.request.url, ["http", "https"].contains(url.scheme ?? "") {
            NSWorkspace.shared.open(url)
        }
        return nil
    }

    /// The Node's page asks for the microphone or camera only once a person
    /// chose to give them to a page beside a conversation; others never.
    func webView(
        _ webView: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin,
        initiatedByFrame frame: WKFrameInfo, type: WKMediaCaptureType,
        decisionHandler: @escaping (WKPermissionDecision) -> Void
    ) {
        guard let node = bridge.origin, frame.isMainFrame, origin.protocol == node.scheme,
            origin.host == node.host, origin.port == node.port ?? 0
        else { return decisionHandler(.deny) }
        decisionHandler(.grant)
    }

    /// A page's file input opens nothing in a web view unless asked here.
    func webView(
        _ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters,
        initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void
    ) {
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.canChooseDirectories = parameters.allowsDirectories
        panel.canChooseFiles = true
        panel.beginSheetModal(for: window) { response in
            completionHandler(response == .OK ? panel.urls : nil)
        }
    }
}

/// WindowWebView keeps the last mouse press, for the page to drag the
/// window from it: the page has no window region of its own in WebKit.
final class WindowWebView: WKWebView {
    private(set) var lastPress: NSEvent?

    override func mouseDown(with event: NSEvent) {
        lastPress = event
        super.mouseDown(with: event)
    }
}

@MainActor
func buttonOriginY(height: CGFloat, parent: NSView, bar: NSView) -> CGFloat {
    let center = NSPoint(x: bar.bounds.midX, y: bar.bounds.midY)
    return parent.convert(center, from: bar).y - height / 2
}
