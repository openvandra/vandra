import AppKit
import ServiceManagement

/// quit terminates the app from the run loop rather than from the main
/// queue: terminating waits on the main queue for the Node to stop, and a
/// block on that queue would hold it.
func quit() {
    NSApp.perform(#selector(NSApplication.terminate(_:)), with: nil, afterDelay: 0)
}

final class AppDelegate: NSObject, NSApplicationDelegate {
    private let main = MainWindow()
    private var status: NSStatusItem?
    private var terminate: DispatchSourceSignal?
    private var describe: DispatchSourceSignal?
    private let updates = Updates()
    #if AUTOMATION
    private var automation: Automation?
    #endif
    private lazy var node: Node = {
        let fm = FileManager.default
        let support = fm.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        let library = fm.urls(for: .libraryDirectory, in: .userDomainMask)[0]
        // The same directory vandra node uses by default. The overrides keep
        // a trial run away from the real Node's state and agents.
        let env = ProcessInfo.processInfo.environment
        return Node(
            binary: Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/vandra"),
            dir: env["VANDRA_DIR"].map { URL(fileURLWithPath: $0) } ?? support.appendingPathComponent("vandra"),
            scratch: env["VANDRA_SCRATCH"].map { URL(fileURLWithPath: $0) },
            logs: env["VANDRA_LOGS"].map { URL(fileURLWithPath: $0) } ?? library.appendingPathComponent("Logs/Vandra"),
            listen: env["VANDRA_LISTEN"] ?? "127.0.0.1:7878",
            agents: env["VANDRA_AGENTS"] ?? "auto")
    }()

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.mainMenu = mainMenu()
        status = statusItem()
        main.bridge.log = PageLog(logs: node.logs)
        main.bridge.rejoin = { [weak self] link in self?.rejoin(link) }
        node.onLink = { [weak self] link in self?.main.open(link) }
        node.onFailure = { [weak self] message in
            self?.main.setupFailed(message)
            self?.failed(message)
        }
        if !node.isManagedByService && Setup.needed(dir: node.dir) {
            let setup = Setup(binary: node.binary, dir: node.dir)
            setup.onReady = { [weak self] name in self?.node.start(networkName: name) }
            main.openSetup(setup)
        } else {
            node.start()
        }
        main.show()
        openAtLoginOnce()
        updates.onUpdate = { [weak self] bundle in self?.relaunch(bundle) }
        updates.start()
        #if AUTOMATION
        automation = Automation(main: main)
        #endif
        // A plain kill quits as the menu does, stopping the Node in order.
        // The main queue waits while an alert is up, so the signal is taken
        // off it and run in every run loop mode, closing the alert first.
        signal(SIGTERM, SIG_IGN)
        terminate = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .global())
        terminate?.setEventHandler {
            RunLoop.main.perform(inModes: [.common, .modalPanel]) {
                if NSApp.modalWindow != nil { NSApp.abortModal() }
                quit()
            }
            // A block given to a run loop waits for it to wake on its own.
            CFRunLoopWakeUp(CFRunLoopGetMain())
        }
        terminate?.resume()
        // SIGUSR1 writes what the page shows to its log, to tell a page
        // with nothing to show from one that shows nothing.
        signal(SIGUSR1, SIG_IGN)
        describe = DispatchSource.makeSignalSource(signal: SIGUSR1, queue: .main)
        describe?.setEventHandler { [weak self] in self?.main.describePage() }
        describe?.resume()
    }

    /// Links opened with the app, also when they launch it, go to the
    /// page as they are; it reads them, and they do nothing until the
    /// person confirms there.
    func application(_ application: NSApplication, open urls: [URL]) {
        for url in urls {
            guard let route = openRoute(url) else { continue }
            main.openLink(route)
        }
    }

    /// rejoin has this machine join the Network link invites to, as the
    /// person chose on the page: the Node stops, agents carry on with
    /// their turns, and the first launch's page joins, dropping the
    /// Network it was in.
    private func rejoin(_ link: String) {
        if node.isManagedByService {
            let alert = NSAlert()
            alert.messageText = "Managed by the Vandra background service"
            alert.informativeText = "This directory is managed by the background service. Uninstall the service with \"vandra service uninstall\" before joining a different Network."
            alert.runModal()
            return
        }
        node.detach { [weak self] in
            guard let self else { return }
            let setup = Setup(binary: node.binary, dir: node.dir, force: true)
            setup.onReady = { [weak self] name in self?.node.start(networkName: name) }
            main.openSetup(setup, route: joinRoute(link))
        }
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool {
        main.show()
        return true
    }

    /// Quitting leaves the agents' turns running, as a relaunch does: the
    /// Node of the app opened next follows them. A turn is stopped from
    /// its conversation, not by closing the app.
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        node.detach { NSApp.reply(toApplicationShouldTerminate: true) }
        return .terminateLater
    }

    /// relaunch starts the version installed in place of this one, leaving
    /// the agents' turns running for its Node to follow, once the runs it
    /// answers for other Networks have finished.
    private func relaunch(_ bundle: URL) {
        let front = NSApp.isActive
        // Let the main queue finish detaching and the run loop deliver quit.
        if NSApp.modalWindow != nil { NSApp.abortModal() }
        // The settings this app was given in its environment go on to the
        // new one, which would otherwise start on the default directory.
        let settings = [
            "VANDRA_DIR", "VANDRA_LISTEN", "VANDRA_LOGS", "VANDRA_AGENTS", "VANDRA_SCRATCH",
            "VANDRA_WEBVIEW", "VANDRA_UPDATE_MANIFEST", "VANDRA_PAIRING_TRUSTED_HOSTS",
        ]
        let env = ProcessInfo.processInfo.environment.filter { settings.contains($0.key) }
            .flatMap { ["--env", "\($0.key)=\($0.value)"] }
        node.drainThenDetach {
            // Opened once this app has gone, so that the new one is the
            // only one. Launch Services can refuse an app it still sees
            // quitting, so a refused open is tried again, and logged. The
            // log's folder may not be there yet, as before a first Setup
            // ends, and a log that cannot be written must not stop the open.
            let open = Process()
            open.executableURL = URL(fileURLWithPath: "/bin/sh")
            open.environment = ["PATH": "/usr/bin:/bin"]
            open.arguments = [
                "-c",
                """
                log=$1; shift
                mkdir -p "${log%/*}" 2>/dev/null
                { : >>"$log"; } 2>/dev/null || log=/dev/null
                while kill -0 \(getpid()) 2>/dev/null; do sleep 0.1; done
                for i in 1 2 3 4 5 6 7 8 9 10; do
                  /usr/bin/open "$@" 2>>"$log" && exit 0
                  sleep 1
                done
                exit 1
                """,
                "sh", self.node.logs.appendingPathComponent("relaunch.log").path,
            ] + (front ? [] : ["-g"]) + env + [bundle.path]
            try? open.run()
            quit()
        }
    }

    private func failed(_ message: String) {
        let alert = NSAlert()
        alert.messageText = node.isManagedByService
            ? "Vandra could not connect to its background service"
            : "Vandra could not start its Node"
        alert.informativeText = message + "\n\nThe log is in ~/Library/Logs/Vandra."
        alert.addButton(withTitle: "Try Again")
        alert.addButton(withTitle: "Quit")
        switch alert.runModal() {
        case .alertFirstButtonReturn: node.start()
        case .alertSecondButtonReturn: quit()
        default: break // a kill or an update already requested termination
        }
    }

    @objc private func showWindow() { main.show() }

    @objc private func newConversation() {
        main.web.evaluateJavaScript("window.dispatchEvent(new Event('vandra:new-conversation'))")
    }

    @objc private func reload() { main.web.reload() }

    /// A Node is to be there after its Mac restarts: the app opens at login
    /// unless someone turned that off. It is turned on once, so turning it
    /// off in the menu stays off; a trial run with its own directory leaves
    /// it alone.
    private func openAtLoginOnce() {
        let key = "openAtLoginSet"
        guard !node.isManagedByService,
              ProcessInfo.processInfo.environment["VANDRA_DIR"] == nil,
              !UserDefaults.standard.bool(forKey: key) else { return }
        let service = SMAppService.mainApp
        if service.status != .enabled {
            do { try service.register() } catch { return }
        }
        UserDefaults.standard.set(true, forKey: key)
    }

    @objc private func toggleLogin(_ item: NSMenuItem) {
        let service = SMAppService.mainApp
        do {
            if service.status == .enabled { try service.unregister() } else { try service.register() }
        } catch {
            NSAlert(error: error).runModal()
        }
    }

    private func statusItem() -> NSStatusItem {
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        let image = NSImage(named: "VandraStatus")
        image?.size = NSSize(width: 18, height: 18)
        image?.isTemplate = true
        image?.accessibilityDescription = "Vandra"
        item.button?.image = image
        let menu = NSMenu()
        menu.delegate = self
        menu.addItem(withTitle: "Open Vandra", action: #selector(showWindow), keyEquivalent: "")
        menu.addItem(.separator())
        menu.addItem(withTitle: "Open at Login", action: #selector(toggleLogin(_:)), keyEquivalent: "")
        menu.addItem(.separator())
        menu.addItem(withTitle: "Quit Vandra", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "")
        item.menu = menu
        return item
    }
}

extension AppDelegate: NSMenuDelegate {
    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.item(withTitle: "Open at Login")?.state = SMAppService.mainApp.status == .enabled ? .on : .off
    }
}

extension AppDelegate {
    func mainMenu() -> NSMenu {
        let bar = NSMenu()
        func submenu(_ title: String, _ items: [NSMenuItem]) {
            let m = NSMenu(title: title)
            items.forEach(m.addItem)
            let holder = NSMenuItem()
            holder.submenu = m
            bar.addItem(holder)
        }
        func item(_ title: String, _ action: Selector?, _ key: String, _ mods: NSEvent.ModifierFlags = .command) -> NSMenuItem {
            let i = NSMenuItem(title: title, action: action, keyEquivalent: key)
            i.keyEquivalentModifierMask = mods
            return i
        }
        submenu("Vandra", [
            item("About Vandra", #selector(NSApplication.orderFrontStandardAboutPanel(_:)), ""),
            .separator(),
            item("Hide Vandra", #selector(NSApplication.hide(_:)), "h"),
            item("Hide Others", #selector(NSApplication.hideOtherApplications(_:)), "h", [.command, .option]),
            item("Show All", #selector(NSApplication.unhideAllApplications(_:)), ""),
            .separator(),
            item("Quit Vandra", #selector(NSApplication.terminate(_:)), "q"),
        ])
        submenu("File", [
            item("New Conversation", #selector(newConversation), "n"),
        ])
        submenu("Edit", [
            item("Undo", Selector(("undo:")), "z"),
            item("Redo", Selector(("redo:")), "z", [.command, .shift]),
            .separator(),
            item("Cut", #selector(NSText.cut(_:)), "x"),
            item("Copy", #selector(NSText.copy(_:)), "c"),
            item("Paste", #selector(NSText.paste(_:)), "v"),
            item("Select All", #selector(NSText.selectAll(_:)), "a"),
        ])
        submenu("View", [
            item("Reload", #selector(reload), "r"),
            item("Enter Full Screen", #selector(NSWindow.toggleFullScreen(_:)), "f", [.command, .control]),
        ])
        let window = [
            item("Minimize", #selector(NSWindow.performMiniaturize(_:)), "m"),
            item("Close", #selector(NSWindow.performClose(_:)), "w"),
            .separator(),
            item("Vandra", #selector(showWindow), "0"),
        ]
        submenu("Window", window)
        NSApp.windowsMenu = bar.items.last?.submenu
        return bar
    }
}
