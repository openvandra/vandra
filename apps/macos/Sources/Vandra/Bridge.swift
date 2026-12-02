import AppKit
import WebKit

/// Bridge answers the web client's requests for what only the OS can do,
/// and only from the Node's own UI.
final class Bridge: NSObject, WKScriptMessageHandlerWithReply {
    /// The origin the Node's UI is served from, once known.
    var origin: URL?
    var deviceKey: [String: Any]?
    var notifier: Notifier?
    var log: PageLog?
    /// The first launch's choice, answered only on the app's own page.
    var setup: Setup?
    var setupNode: ((@escaping (Any?, String?) -> Void) -> Void)?
    var setupOpen: (() -> Void)?
    /// moveWindow drags ("drag") or zooms ("zoom") the window, as its
    /// titlebar in the page asks.
    var moveWindow: ((String) -> Void)?
    /// copyFile puts the file at a page's blob: URL on the clipboard, as
    /// a file of the name given.
    var copyFile: ((URL, String, @escaping (Any?, String?) -> Void) -> Void)?
    /// saveFile saves the page's completed blob under its original name.
    var saveFile: ((URL, String, @escaping (Any?, String?) -> Void) -> Void)?
    /// rejoin has this machine join the Network an invite link names, in
    /// place of its own, as the person confirmed on the page.
    var rejoin: ((String) -> Void)?

    func userContentController(
        _ controller: WKUserContentController, didReceive message: WKScriptMessage,
        replyHandler: @escaping (Any?, String?) -> Void
    ) {
        guard message.frameInfo.isMainFrame else { return replyHandler(nil, "not allowed") }
        guard let body = message.body as? [String: Any], let kind = body["kind"] as? String else {
            return replyHandler(nil, "malformed request")
        }
        let from = message.frameInfo.securityOrigin
        if from.protocol == appScheme {
            return answerSetup(kind, body, replyHandler)
        }
        guard let origin, from.protocol == origin.scheme, from.host == origin.host, from.port == origin.port ?? 0
        else { return replyHandler(nil, "not allowed") }
        switch kind {
        case "deviceKey":
            replyHandler(deviceKey, nil)
        case "notify":
            guard let title = body["title"] as? String, let text = body["body"] as? String,
                let target = body["target"] as? String, isRoute(target)
            else { return replyHandler(nil, "malformed notice") }
            notifier?.post(title: String(title.prefix(200)), body: String(text.prefix(500)), target: target)
            replyHandler(nil, nil)
        case "pageError":
            guard let error = body["error"] as? String else { return replyHandler(nil, "malformed error") }
            log?.write(error)
            replyHandler(nil, nil)
        case "openPath":
            guard let path = body["path"] as? String, let target = localTarget(path) else {
                return replyHandler(nil, "invalid path")
            }
            switch target {
            case .application(let url):
                NSWorkspace.shared.openApplication(at: url, configuration: .init()) { _, error in
                    DispatchQueue.main.async { replyHandler(nil, error?.localizedDescription) }
                }
            case .folder(let url):
                replyHandler(nil, NSWorkspace.shared.open(url) ? nil : "could not open the folder")
            case .reveal(let url):
                NSWorkspace.shared.activateFileViewerSelecting([url])
                replyHandler(nil, nil)
            }
        case "copyFile", "saveFile":
            guard let link = body["url"] as? String, let url = pageBlob(link, of: origin),
                let name = body["name"] as? String, (1...255).contains(name.utf8.count)
            else { return replyHandler(nil, "malformed file") }
            guard let take = kind == "copyFile" ? copyFile : saveFile else {
                return replyHandler(nil, "not allowed")
            }
            take(url, name, replyHandler)
        case "rejoin":
            guard let link = body["link"] as? String, link.utf8.count <= 4096 else {
                return replyHandler(nil, "malformed link")
            }
            replyHandler(nil, nil)
            rejoin?(link)
        case "dragWindow":
            moveWindow?("drag")
            replyHandler(nil, nil)
        case "zoomWindow":
            moveWindow?("zoom")
            replyHandler(nil, nil)
        default:
            replyHandler(nil, "unknown request")
        }
    }

    private func answerSetup(_ kind: String, _ body: [String: Any], _ reply: @escaping (Any?, String?) -> Void) {
        guard let setup else { return reply(nil, "not allowed") }
        func failed(_ error: Error) { reply(nil, error.localizedDescription) }
        switch kind {
        case "setupName":
            reply(NSFullUserName(), nil)
        case "setupDiscover":
            setup.discover { result in
                switch result {
                case .success(let found): reply(found, nil)
                case .failure(let error): failed(error)
                }
            }
        case "setupStart":
            guard let name = body["name"] as? String, (1...64).contains(name.utf8.count),
                !name.unicodeScalars.contains(where: { $0.value < 0x20 || (0x7f...0x9f).contains($0.value) })
            else { return reply(nil, "invalid name") }
            setup.start(name: name)
            reply(nil, nil)
        case "setupJoin":
            guard let link = body["link"] as? String, link.utf8.count <= 4096 else {
                return reply(nil, "malformed link")
            }
            setup.join(link: link) { result in
                switch result {
                case .success(let code): reply(code, nil)
                case .failure(let error): failed(error)
                }
            }
        case "setupWait":
            setup.wait { result in
                switch result {
                case .success: reply(nil, nil)
                case .failure(let error): failed(error)
                }
            }
        case "setupNode":
            setupNode?(reply)
        case "setupOpen":
            reply(nil, nil)
            setupOpen?()
        case "setupLocalNetwork":
            // Privacy & Security, where Local Network is listed; it has no
            // anchor of its own to open at.
            let pane = "x-apple.systempreferences:com.apple.preference.security"
            NSWorkspace.shared.open(URL(string: pane)!)
            reply(nil, nil)
        case "setupCancel":
            setup.cancel()
            reply(nil, nil)
        default:
            reply(nil, "unknown request")
        }
    }
}

/// isRoute says whether s is a route of the web client a notice may open:
/// a conversation's, on this Node or, by its key's start, on another.
func isRoute(_ s: String) -> Bool {
    s.range(of: "^#/(n/[0-9a-f]{12}/)?c/[a-z2-7]{26}$", options: .regularExpression) != nil
}

/// pageBlob is link as a URL if it is a blob: URL the page at origin made,
/// none other's.
func pageBlob(_ link: String, of origin: URL) -> URL? {
    guard link.hasPrefix("blob:"), let url = URL(string: link),
        let inner = URL(string: String(link.dropFirst("blob:".count))),
        inner.scheme == origin.scheme, inner.host == origin.host, inner.port == origin.port
    else { return nil }
    return url
}
