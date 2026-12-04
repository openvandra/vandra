import Foundation

/// What the page tells the app: whether the workspace shows, how to pair,
/// whether to look for Nodes on the local network, and what the vertical
/// bar shows.
enum ShellMessage: Equatable {
    case view(workspace: Bool)
    case bar(BarState)
    case readBar
    case pair(scan: Bool)
    case discover(on: Bool)

    init?(body: Any, mainFrame: Bool, scheme: String, host: String, port: Int) {
        guard mainFrame, scheme == LocalOrigin.url.scheme, host == LocalOrigin.url.host,
              port == Int(LocalOrigin.port),
              let body = body as? [String: Any], body.count == 2 else { return nil }
        if body["kind"] as? String == "discover", let on = body["on"] as? NSNumber,
           CFGetTypeID(on) == CFBooleanGetTypeID() {
            self = .discover(on: on.boolValue)
            return
        }
        guard let body = body as? [String: String] else { return nil }
        if body["kind"] == "bar" {
            if body["do"] == "read" {
                self = .readBar
                return
            }
            guard let state = body["state"].flatMap(BarState.init(json:)) else { return nil }
            self = .bar(state)
            return
        }
        switch (body["kind"], body["view"], body["how"]) {
        case ("view", "workspace", nil): self = .view(workspace: true)
        case ("view", "setup", nil): self = .view(workspace: false)
        case ("pair", nil, "scan"): self = .pair(scan: true)
        case ("pair", nil, "paste"): self = .pair(scan: false)
        default: return nil
        }
    }
}
