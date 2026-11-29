#if AUTOMATION
import AppKit
import WebKit

/// Automation lets scripts/test-macos.sh drive a test build, which only
/// builds compiled with -DAUTOMATION are: it runs each request written into
/// $VANDRA_AUTOMATION as <name>.req and writes the result to <name>.out.
/// A request is JavaScript run in the page, or one of: snapshot (the web
/// view, to <name>.png), notices (those posted, as JSON),
/// appearance:light|dark, size:<w>x<h> and key:cmd+<key>.
final class Automation {
    private let dir: URL
    private let main: MainWindow
    private var seen = Set<String>()
    private var timer: Timer?

    init?(main: MainWindow) {
        guard let path = ProcessInfo.processInfo.environment["VANDRA_AUTOMATION"] else { return nil }
        dir = URL(fileURLWithPath: path)
        self.main = main
        // WebKit pauses a page whose window is covered, and a test's window
        // usually is: macOS does not bring an app started by a script forward.
        main.window.level = .floating
        main.window.orderFrontRegardless()
        timer = Timer.scheduledTimer(withTimeInterval: 0.1, repeats: true) { [weak self] _ in self?.poll() }
    }

    private func poll() {
        let names = (try? FileManager.default.contentsOfDirectory(atPath: dir.path)) ?? []
        for file in names.sorted() where file.hasSuffix(".req") && !seen.contains(file) {
            seen.insert(file)
            let name = String(file.dropLast(4))
            guard let text = try? String(contentsOf: dir.appendingPathComponent(file), encoding: .utf8) else { continue }
            run(text, reply: { self.write(name, $0) }, image: dir.appendingPathComponent(name + ".png"))
        }
    }

    private func write(_ name: String, _ result: String) {
        let tmp = dir.appendingPathComponent(name + ".tmp")
        try? result.write(to: tmp, atomically: false, encoding: .utf8)
        try? FileManager.default.moveItem(at: tmp, to: dir.appendingPathComponent(name + ".out"))
    }

    private func run(_ text: String, reply: @escaping (String) -> Void, image: URL) {
        if text == "snapshot" {
            main.web.takeSnapshot(with: nil) { img, err in
                guard let img, let tiff = img.tiffRepresentation, let rep = NSBitmapImageRep(data: tiff),
                    let png = rep.representation(using: .png, properties: [:])
                else { return reply("error \(err?.localizedDescription ?? "no image")") }
                do { try png.write(to: image); reply("ok") } catch { reply("error \(error)") }
            }
        } else if text == "notices" {
            let data = (try? JSONSerialization.data(withJSONObject: Notifier.posted, options: .sortedKeys)) ?? Data()
            reply("ok " + (String(data: data, encoding: .utf8) ?? "[]"))
        } else if let mode = text.stripping("appearance:") {
            NSApp.appearance = NSAppearance(named: mode == "dark" ? .darkAqua : .aqua)
            reply("ok")
        } else if let key = text.stripping("key:cmd+") {
            // Sent through the app as a typed one is, so menus and the web
            // view's key equivalents see it before the page does.
            guard let code = keyCodes[key] else { return reply("error key") }
            for type in [NSEvent.EventType.keyDown, .keyUp] {
                guard let event = NSEvent.keyEvent(
                    with: type, location: .zero, modifierFlags: .command,
                    timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: main.window.windowNumber,
                    context: nil, characters: key, charactersIgnoringModifiers: key, isARepeat: false,
                    keyCode: code)
                else { return reply("error key") }
                NSApp.sendEvent(event)
            }
            reply("ok")
        } else if let size = text.stripping("size:") {
            let wh = size.split(separator: "x").compactMap { Double($0) }
            guard wh.count == 2 else { return reply("error size") }
            main.window.setContentSize(NSSize(width: wh[0], height: wh[1]))
            reply("ok")
        } else {
            main.web.callAsyncJavaScript(text, arguments: [:], in: nil, in: .page) { result in
                switch result {
                case .success(let v): reply("ok \(v)")
                case .failure(let e): reply("error \(e)")
                }
            }
        }
    }
}

/// keyCodes are the ANSI key codes of the keys a test presses.
private let keyCodes: [String: UInt16] = ["k": 40]

extension String {
    fileprivate func stripping(_ prefix: String) -> String? {
        hasPrefix(prefix) ? String(dropFirst(prefix.count)) : nil
    }
}
#endif
