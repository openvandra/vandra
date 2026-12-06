import UIKit
import WebKit
import notify

final class WebViewController: UIViewController, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler {
    private var web: WKWebView?
    private var backdrop: NSKeyValueObservation?
    /// The page's scroll, put back within its end while no keyboard is up
    /// (see settle).
    private var scrolled: NSKeyValueObservation?
    private var settling: DispatchWorkItem?
    private var reloaded = Date.distantPast
    private var discovery: LanDiscovery?
    /// discovering says the page asked to hear of Nodes on the local network.
    private var discovering = false
    /// The screen the app was last laid out on.
    private var screen: UIScreen?
    /// The workspace's buttons in the system's vertical bar (a VerticalBar),
    /// shown once the page says what they show.
    private var bar: AnyObject?
    private var barState: BarState?
    /// The vertical bar's edge last told to the page.
    private var edgeNotice = BarEdgeNotice()
    /// The web view to the safe area's foot, or past it to the screen's
    /// while the bar shows (see tellFoot).
    private var toSafeFoot: NSLayoutConstraint?
    private var toFoot: NSLayoutConstraint?
    /// The web view to the safe area's top, or to the screen's where the
    /// page's top row goes in the system's (see tellRow).
    private var toSafeTop: NSLayoutConstraint?
    private var toTop: NSLayoutConstraint?
    /// The vertical bar shows.
    private var barShown = false
    private var topRow: TopRow?
    private var toldRow: TopRow??
    private var toldFoot: CGFloat?
    /// The room for the window's own buttons last told to the page.
    private var toldControls: CGFloat?
    /// Measures left before the bar has laid out (see tellFoot).
    private var footTries = 0
    /// The keyboard is up: the system would squeeze the bar to an
    /// overflow menu beside it.
    private var keyboard = KeyboardUp()
    private var typing: Bool { keyboard.up }
    private lazy var downloads = ShareDownloads(presenter: self)
    /// Where describePage writes, in the app's container.
    private let pageLog = PageLog(logs: FileManager.default.urls(for: .libraryDirectory, in: .userDomainMask)[0]
        .appendingPathComponent("Logs/Vandra"))
    private var describeToken: Int32 = 0
    private lazy var pairing = PairController(presenter: self) { [weak self] page in
        self?.open(page)
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        title = "Vandra"
        view.backgroundColor = .systemBackground
        let scan = UIAction(title: "Scan QR code", image: UIImage(systemName: "qrcode.viewfinder")) { [weak self] _ in
            self?.pairing.scan()
        }
        let paste = UIAction(title: "Paste link", image: UIImage(systemName: "doc.on.clipboard")) { [weak self] _ in
            self?.pairing.paste()
        }
        navigationItem.rightBarButtonItem = UIBarButtonItem(title: "Pair", menu: UIMenu(children: [scan, paste]))
        navigationItem.rightBarButtonItem?.isEnabled = false
        // Nothing is looked for while the app is away.
        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(background), name: UIApplication.didEnterBackgroundNotification, object: nil)
        center.addObserver(self, selector: #selector(foreground), name: UIApplication.willEnterForegroundNotification, object: nil)
        center.addObserver(self, selector: #selector(keyboardMoves), name: UIResponder.keyboardWillChangeFrameNotification, object: nil)
        // Back once the keyboard has gone: the bar, laid out while it goes,
        // would be measured mid-way (see tellFoot).
        center.addObserver(self, selector: #selector(keyboardHides), name: UIResponder.keyboardDidHideNotification, object: nil)
        // As SIGUSR1 does for the macOS app: the Darwin notification
        // describePageNotification, posted from a Mac the phone trusts
        // (devicectl device notification post) or in the Simulator
        // (notifyutil -p), writes what the page shows to its log, to tell
        // a page with nothing to show from one that shows nothing.
        notify_register_dispatch(Self.describePageNotification, &describeToken, .main) { [weak self] _ in
            self?.describePage()
        }
        if #available(iOS 27.1, *) {
            let bar = VerticalBar { [weak self] tap in self?.tell(tap.json) }
            self.bar = bar
            toolbarItems = bar.items
            registerForTraitChanges(UITraitCollection.systemTraitsAffectingVerticalBarEdge) { (self: Self, _) in
                self.tellEdge()
                self.showBar()
            }
        }
    }

    /// The side of the screen the system's vertical bar is on, as the page
    /// hears it: "none" where the phone has none, or not in this shape.
    private var barEdge: String {
        guard #available(iOS 27.1, *) else { return "none" }
        return switch traitCollection.verticalBarEdge {
        case .leading: "leading"
        case .trailing: "trailing"
        default: "none"
        }
    }

    private func tellEdge(requested: Bool = false) {
        if let message = edgeNotice.message(edge: barEdge, requested: requested) { tell(message) }
    }

    /// The bar is shown while the page has a vertical bar to fill.
    private func showBar() {
        guard #available(iOS 27.1, *) else { return }
        if let barState, let bar = bar as? VerticalBar, bar.show(barState) {
            // Given again, for the system to draw the changed badge.
            toolbarItems = []
            toolbarItems = bar.items
        }
        let shown = barState != nil && barEdge != "none"
        barShown = shown
        navigationController?.setToolbarHidden(!shown || typing, animated: false)
        placeWeb()
        // And once the bar has settled where it is shown again.
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.4) { [weak self] in self?.tellFoot() }
        // The bar's glass follows the page's theme, not the phone's.
        navigationController?.overrideUserInterfaceStyle = shown ? (barState?.dark == true ? .dark : .light) : .unspecified
    }

    /// Beside the bar, or with the page's top row in the system's, the
    /// page reaches the screen's foot, keeping the home indicator's room
    /// itself (env(safe-area-inset-bottom), viewport-fit=cover): no inset
    /// for WebKit to scroll it by. With its top row in the system's, it
    /// reaches the screen's top too. The one let go before the other
    /// holds: never both.
    private func placeWeb() {
        let foot = barShown || topRow != nil
        swap(toSafeFoot, toFoot, foot)
        swap(toSafeTop, toTop, topRow != nil)
        web?.scrollView.contentInsetAdjustmentBehavior = foot ? .never : .automatic
        view.setNeedsLayout()
    }

    private func swap(_ safe: NSLayoutConstraint?, _ edge: NSLayoutConstraint?, _ toEdge: Bool) {
        if toEdge {
            safe?.isActive = false
            edge?.isActive = true
        } else {
            edge?.isActive = false
            safe?.isActive = true
        }
    }

    /// Where the system's row for a bar along the top lies inside the top
    /// safe area (TopRow), the page's top row goes there: its height from
    /// the screen's top, the row's top and its end's room on the page's
    /// root (`--agent-app-titlebar-height`, `-top`, `-end`; its start's,
    /// tellControls).
    private func tellRow() {
        guard #available(iOS 27.2, *), let web else { return }
        let row = barEdge == "none"
            ? TopRow.within(bar: view.layoutGuide(for: .bar(onEdge: UIRectEdge.top)).layoutFrame,
                            width: view.bounds.width, safeTop: view.safeAreaInsets.top)
            : nil
        guard toldRow != .some(row) else { return }
        toldRow = .some(row)
        topRow = row
        placeWeb()
        let root = "document.documentElement.style"
        let set = row.map {
            ["--agent-app-titlebar-height": $0.top + $0.height, "--agent-app-titlebar-top": $0.top, "--agent-app-titlebar-end": $0.end]
                .map { "\(root).setProperty('\($0.key)', '\($0.value)px')" }.joined(separator: ";")
        } ?? ["--agent-app-titlebar-height", "--agent-app-titlebar-top", "--agent-app-titlebar-end"]
            .map { "\(root).removeProperty('\($0)')" }.joined(separator: ";")
        web.evaluateJavaScript(set, completionHandler: nil)
        toldControls = nil
        tellControls()
    }

    deinit {
        notify_cancel(describeToken)
    }

    static let describePageNotification = "dev.vandra.ios.describe-page"

    /// describePage writes the page's own account of what it shows to the
    /// page's log (Library/Logs/Vandra/page.log in the app's container).
    private func describePage() {
        guard let web else { return pageLog.write("state no page") }
        web.evaluateJavaScript("window.vandraPageState?.() ?? 'no state'") { [weak self] result, error in
            self?.pageLog.write("state \(result as? String ?? error?.localizedDescription ?? "none")")
        }
    }

    @objc private func keyboardMoves(_ note: Notification) {
        guard let end = note.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? CGRect,
              let screen = view.window?.windowScene?.screen else { return }
        if keyboard.moves(to: view.convert(end, from: screen.coordinateSpace), over: view.bounds) { showBar() }
    }

    @objc private func keyboardHides() {
        if keyboard.gone() {
            showBar()
            settleSoon()
        }
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        tellRow()
        tellControls()
        tellFoot()
        // Again once the bar has laid out in the new size.
        DispatchQueue.main.async { [weak self] in self?.tellFoot() }
    }

    /// While the bar shows, the page reaches the screen's foot, its last line
    /// (the composer) ending where the bar's last capsule does:
    /// `--shell-bottom` on its root. The shared inset keeps viewers above it
    /// too. The bar lays out after the view, so its
    /// capsule is measured again once it has.
    private func tellFoot() {
        guard #available(iOS 27.1, *), let web else { return }
        var inset: CGFloat?
        if typing {
            // The bar is put away and the keyboard is the screen's foot:
            // the composer rests on it.
            if barShown { inset = 0 }
        } else if barShown {
            if #available(iOS 27.2, *) {
                inset = (bar as? VerticalBar)?.footInset(in: view, edge: barEdge == "leading" ? .left : .right)
            }
            if inset == nil {
                if footTries > 0 {
                    footTries -= 1
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.05) { [weak self] in self?.tellFoot() }
                }
                return
            }
        }
        footTries = 40
        guard inset != toldFoot else { return }
        toldFoot = inset
        let root = "document.documentElement.style"
        let shellInset = inset.map { "\(root).setProperty('--shell-bottom', '\($0)px')" }
            ?? "\(root).removeProperty('--shell-bottom')"
        web.evaluateJavaScript("\(shellInset); \(root).setProperty('--agent-app-inset-bottom', '\(inset ?? 0)px')",
            completionHandler: nil)
    }

    /// The page's top row starts past the window's own buttons, in a
    /// window that has them: `--agent-app-titlebar-inset` on its root.
    private func tellControls() {
        guard #available(iOS 26, *), let web else { return }
        // In the system's row, from its start (the bar's own 8px in).
        let inset = max(WindowControls.inset(safe: view.safeAreaInsets,
                                             cornered: view.edgeInsets(for: .safeArea(cornerAdaptation: .horizontal))),
                        (topRow?.start ?? 8) - 8)
        guard inset != toldControls else { return }
        toldControls = inset
        let root = "document.documentElement.style"
        web.evaluateJavaScript(inset > 0 ? "\(root).setProperty('--agent-app-titlebar-inset', '\(inset)px')"
            : "\(root).removeProperty('--agent-app-titlebar-inset')", completionHandler: nil)
    }

    private func forgetBar() {
        barState = nil
        edgeNotice = BarEdgeNotice()
        toldFoot = nil
        showBar()
    }

    override func viewIsAppearing(_ animated: Bool) {
        super.viewIsAppearing(animated)
        screen = view.window?.windowScene?.screen
    }

    /// A foldable moves the app between its screens. WebKit keeps the
    /// keyboard's overlap from the screen it left, scrolling the page out of
    /// view, until the keyboard comes up again: it is put away instead, and
    /// the page's field let go with it. WebKit leaves the field focused
    /// without its keyboard, and the page would take it as up: a press on
    /// the composer would be the field's (a loupe), not talking.
    override func viewWillTransition(to size: CGSize, with coordinator: UIViewControllerTransitionCoordinator) {
        super.viewWillTransition(to: size, with: coordinator)
        let now = view.window?.windowScene?.screen
        if let screen, now !== screen {
            view.endEditing(true)
            web?.evaluateJavaScript("document.activeElement?.blur()", completionHandler: nil)
        }
        screen = now
        coordinator.animate(alongsideTransition: nil) { [weak self] _ in self?.settleSoon() }
    }

    /// While no keyboard is up, the page is kept within its end: WebKit
    /// can leave it scrolled by part of the keyboard's height, its top out
    /// of view and nothing under its foot, after a keyboard that went (as
    /// the app moves to a foldable's other screen) or only began to rise
    /// (a field focused by a long press), at times after the keyboard's
    /// last word. Whenever the page scrolls, then, not on one event.
    private func settleSoon() {
        settling?.cancel()
        let work = DispatchWorkItem { [weak self] in self?.settle() }
        settling = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.3, execute: work)
    }

    private func settle() {
        guard !typing, let scroll = web?.scrollView, !scroll.isDragging, !scroll.isDecelerating else { return }
        let end = max(0, scroll.contentSize.height - scroll.bounds.height + scroll.adjustedContentInset.bottom)
        if scroll.contentOffset.y > end { scroll.setContentOffset(CGPoint(x: scroll.contentOffset.x, y: end), animated: false) }
    }

    @objc private func background() {
        stopDiscovery()
    }

    @objc private func foreground() {
        if discovering { discover() }
    }

    func open(_ url: URL = LocalOrigin.url) {
        loadViewIfNeeded()
        navigationController?.setNavigationBarHidden(false, animated: false)
        // A fresh web view makes fragment-only pairing a single document load.
        forgetPage()
        web?.stopLoading()
        web?.configuration.userContentController.removeScriptMessageHandler(forName: "vandraShell")
        web?.removeFromSuperview()
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .default()
        config.allowsInlineMediaPlayback = true
        // Without it requestFullscreen is missing on an iPad: a video's
        // full screen button does nothing.
        config.preferences.isElementFullscreenEnabled = true
        config.userContentController.add(WeakShellHandler(self), name: "vandraShell")
        config.userContentController.addUserScript(WKUserScript(
            source: DeviceName.script(UIDevice.current.name), injectionTime: .atDocumentStart, forMainFrameOnly: true))
        // The page covers its web view: env(safe-area-inset-*) says where the
        // web view meets a safe area, as only the screen's foot does, beside
        // the vertical bar. The web view keeps clear of the others.
        config.userContentController.addUserScript(WKUserScript(
            source: "(m => m && !m.content.includes('viewport-fit') && (m.content += ', viewport-fit=cover'))"
                + "(document.querySelector('meta[name=viewport]'))",
            injectionTime: .atDocumentEnd, forMainFrameOnly: true))
        let web = WKWebView(frame: .zero, configuration: config)
        web.allowsLinkPreview = false
        web.navigationDelegate = self
        web.uiDelegate = self
        web.translatesAutoresizingMaskIntoConstraints = false
        FormAccessory.hide(in: web)
        view.addSubview(web)
        toldFoot = nil
        footTries = 40
        toSafeFoot = web.bottomAnchor.constraint(equalTo: view.safeAreaLayoutGuide.bottomAnchor)
        toFoot = web.bottomAnchor.constraint(equalTo: view.bottomAnchor)
        toSafeTop = web.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor)
        toTop = web.topAnchor.constraint(equalTo: view.topAnchor)
        toldRow = nil
        topRow = nil
        NSLayoutConstraint.activate([
            toSafeTop!,
            toSafeFoot!,
            web.leadingAnchor.constraint(equalTo: view.safeAreaLayoutGuide.leadingAnchor),
            web.trailingAnchor.constraint(equalTo: view.safeAreaLayoutGuide.trailingAnchor),
        ])
        self.web = web
        scrolled = web.scrollView.observe(\.contentOffset, options: [.new]) { [weak self] scroll, _ in
            MainActor.assumeIsolated {
                guard let self, !self.typing, scroll.contentOffset.y > 0 else { return }
                self.settleSoon()
            }
        }
        // The bars and safe areas around the page take its background.
        backdrop = web.observe(\.underPageBackgroundColor, options: [.initial, .new]) { [weak self] web, _ in
            self?.view.backgroundColor = web.underPageBackgroundColor
        }
        navigationItem.rightBarButtonItem?.isEnabled = true
        web.load(URLRequest(url: url))
    }

    func reloadAfterServerRecovery() {
        web?.reload()
    }

    func failed(_ message: String) {
        loadViewIfNeeded()
        navigationController?.setNavigationBarHidden(false, animated: false)
        forgetPage()
        web?.stopLoading()
        web?.configuration.userContentController.removeScriptMessageHandler(forName: "vandraShell")
        web?.removeFromSuperview()
        web = nil
        backdrop = nil
        scrolled = nil
        view.backgroundColor = .systemBackground
        navigationItem.rightBarButtonItem?.isEnabled = false
        var content = UIContentUnavailableConfiguration.empty()
        content.image = UIImage(systemName: "exclamationmark.triangle")
        content.text = "Vandra could not start"
        content.secondaryText = message
        contentUnavailableConfiguration = content
    }

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        let origin = message.frameInfo.securityOrigin
        guard message.webView === web, message.name == "vandraShell",
              let told = ShellMessage(body: message.body, mainFrame: message.frameInfo.isMainFrame,
                                      scheme: origin.protocol, host: origin.host, port: origin.port) else { return }
        switch told {
        case let .view(workspace):
            navigationController?.setNavigationBarHidden(workspace, animated: false)
            if !workspace {
                barState = nil
                showBar()
            }
        case let .bar(state):
            barState = state
            showBar()
        case .readBar:
            tellEdge(requested: true)
        case .pair(scan: true): pairing.scan()
        case .pair(scan: false): pairing.paste()
        case let .discover(on):
            discovering = on
            if on { discover() } else { stopDiscovery() }
        }
    }

    private func discover() {
        stopDiscovery()
        guard UIApplication.shared.applicationState != .background else { return }
        let discovery = LanDiscovery { [weak self] nodes in self?.tell(FoundNode.json(nodes)) }
        self.discovery = discovery
        discovery.start()
    }

    private func stopDiscovery() {
        discovery?.stop()
        discovery = nil
    }

    /// forgetPage drops what the page asked for, before it goes.
    private func forgetPage() {
        stopDiscovery()
        discovering = false
        forgetBar()
    }

    /// tell posts message, a JSON string, to the page's own window, as the
    /// page hears the app.
    private func tell(_ message: String) {
        guard let web, let url = web.url, url.scheme == LocalOrigin.url.scheme, url.host == LocalOrigin.url.host,
              url.port == LocalOrigin.url.port,
              let literal = String(data: (try? JSONEncoder().encode(message)) ?? Data(), encoding: .utf8)
        else { return }
        web.evaluateJavaScript("window.postMessage(\(literal), location.origin)", completionHandler: nil)
    }

    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
        guard webView === web else { return }
        navigationController?.setNavigationBarHidden(false, animated: false)
        forgetBar()
        toldControls = nil
        toldRow = nil
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        guard webView === web else { return }
        tellEdge()
        // Told while the page was loading, to the document it replaced.
        toldRow = nil
        toldControls = nil
        tellRow()
        tellControls()
    }

    /// iOS ends a page's process to free memory, most often while the app is
    /// in the background, leaving the view blank: the page is loaded again,
    /// but not over and over.
    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        guard webView === web, Date().timeIntervalSince(reloaded) > 10 else { return }
        reloaded = Date()
        webView.reload()
    }

    func webView(
        _ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
        decisionHandler: @escaping (WKNavigationActionPolicy) -> Void
    ) {
        guard let url = action.request.url else { return decisionHandler(.cancel) }
        let local = url.scheme == LocalOrigin.url.scheme && url.host == LocalOrigin.url.host
            && url.port == LocalOrigin.url.port
        if action.shouldPerformDownload, local || ["blob", "data"].contains(url.scheme ?? "") {
            return decisionHandler(.download)
        }
        if url.scheme == LocalOrigin.url.scheme && url.host == LocalOrigin.url.host && url.port == LocalOrigin.url.port {
            return decisionHandler(.allow)
        }
        if action.targetFrame?.isMainFrame != false, ["http", "https", "mailto"].contains(url.scheme ?? "") {
            UIApplication.shared.open(url)
        }
        decisionHandler(.cancel)
    }

    /// What the page cannot show is downloaded, to the share sheet.
    func webView(
        _ webView: WKWebView, decidePolicyFor response: WKNavigationResponse,
        decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void
    ) {
        decisionHandler(response.canShowMIMEType ? .allow : .download)
    }

    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
        downloads.take(download)
    }

    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) {
        downloads.take(download)
    }

    /// The Node's page asks for the microphone or camera only once a person
    /// chose to give them to a page beside a conversation; others never.
    func webView(
        _ webView: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin,
        initiatedByFrame frame: WKFrameInfo, type: WKMediaCaptureType,
        decisionHandler: @escaping (WKPermissionDecision) -> Void
    ) {
        let ours = origin.protocol == LocalOrigin.url.scheme && origin.host == LocalOrigin.url.host
            && origin.port == (LocalOrigin.url.port ?? 0)
        decisionHandler(ours && frame.isMainFrame ? .grant : .deny)
    }

    func webView(
        _ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
        for action: WKNavigationAction, windowFeatures: WKWindowFeatures
    ) -> WKWebView? {
        if let url = action.request.url, ["http", "https"].contains(url.scheme ?? "") {
            UIApplication.shared.open(url)
        }
        return nil
    }
}

private final class WeakShellHandler: NSObject, WKScriptMessageHandler {
    private weak var target: WKScriptMessageHandler?

    init(_ target: WKScriptMessageHandler) {
        self.target = target
    }

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        target?.userContentController(userContentController, didReceive: message)
    }
}
