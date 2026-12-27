import Foundation

/// Node runs the bundled vandra Node, or uses one already running in the
/// same directory, and starts it again when it fails.
final class Node {
    let binary: URL
    let dir: URL
    let logs: URL
    let listen: String
    let agents: String
    /// Called on the main queue with the app identity and the Node's URL.
    var onLink: (AppKey) -> Void = { _ in }
    /// Called on the main queue when the Node keeps failing to start.
    var onFailure: (String) -> Void = { _ in }

    private var process: Process?
    /// The write end of the Node's stdin: when this app ends, however it
    /// ends, the pipe closes and the Node stops.
    private var tether: Pipe?
    // Probes and delayed restarts can finish after detach or a later start.
    private var launchID: UUID?
    private var linked = false
    private var failures = 0
    private var backoff: TimeInterval = 1
    private var path: String?
    private var networkName: String?

    /// Where conversations in no project work; nil leaves it to the Node.
    private let scratch: URL?
    /// Reports whether the background service manages dir.
    private let serviceManaged: () -> Bool

    var isManagedByService: Bool { serviceManaged() }

    init(
        binary: URL, dir: URL, scratch: URL?, logs: URL, listen: String, agents: String,
        serviceManaged: (() -> Bool)? = nil
    ) {
        self.binary = binary
        self.dir = dir
        self.scratch = scratch
        self.logs = logs
        self.listen = listen
        self.agents = agents
        self.serviceManaged = serviceManaged ?? { LaunchAgentConfig.manages(dir: dir) }
    }

    func start(networkName: String? = nil) {
        if let networkName { self.networkName = networkName }
        let launch = UUID()
        launchID = launch
        failures = 0
        // Started again, as after joining another Network, it waits for
        // the new Node's link.
        linked = false
        DispatchQueue.global().async {
            let managed = self.serviceManaged()
            // A Node already serving this directory, such as the background
            // service or one run from a terminal, is used rather than replaced.
            let link = self.appKey()
            let serviceRunning = link == nil && !managed && self.healthReportsService()
            let path = (link == nil && !managed && !serviceRunning) ? loginPath() : nil
            DispatchQueue.main.async {
                guard self.launchID == launch else { return }
                if let link { return self.open(link) }
                if managed || serviceRunning {
                    self.onFailure(
                        "This directory is managed by the Vandra background service, which is not currently available. Check it with \"vandra service status\"."
                    )
                    return
                }
                self.path = path
                self.spawn(for: launch)
            }
        }
    }

    /// detach ends the Node this app started, as for an update or a quit:
    /// agents carry on with their turns, for the next Node to follow. It
    /// calls done on the main queue, never before it returns.
    func detach(then done: @escaping () -> Void) {
        end(signal: SIGTERM, then: done)
    }

    /// relaunchDrain bounds how long the Node lets the runs it answers for
    /// other Networks finish before an update's relaunch: its own drain
    /// limit, and a margin for it to go.
    private static let relaunchDrain: TimeInterval = 3 * 60 + 15

    /// drainThenDetach ends the Node for the version installed in place of
    /// this app: the Node first lets the runs it answers for other
    /// Networks finish, a few minutes at most, then goes as on detach.
    func drainThenDetach(then done: @escaping () -> Void) {
        launchID = nil
        guard let p = process, p.isRunning, let tether else { return DispatchQueue.main.async(execute: done) }
        let out = tether.fileHandleForWriting
        // A Node gone meanwhile must not take this app with it.
        _ = fcntl(out.fileDescriptor, F_SETNOSIGPIPE, 1)
        guard (try? out.write(contentsOf: Data("drain\n".utf8))) != nil else { return end(signal: SIGTERM, then: done) }
        DispatchQueue.global().async {
            let deadline = Date().addingTimeInterval(Self.relaunchDrain)
            while p.isRunning && Date() < deadline { usleep(100_000) }
            DispatchQueue.main.async { self.end(signal: SIGTERM, then: done) }
        }
    }

    private func end(signal: Int32, then done: @escaping () -> Void) {
        launchID = nil
        guard let p = process, p.isRunning else { return DispatchQueue.main.async(execute: done) }
        kill(p.processIdentifier, signal)
        DispatchQueue.global().async {
            let deadline = Date().addingTimeInterval(8)
            while p.isRunning && Date() < deadline { usleep(50_000) }
            if p.isRunning { kill(p.processIdentifier, SIGKILL) }
            DispatchQueue.main.async(execute: done)
        }
    }

    private func open(_ link: AppKey) {
        networkName = nil
        linked = true
        onLink(link)
    }

    private func spawn(for launch: UUID) {
        let p = Process()
        p.executableURL = binary
        p.arguments = [
            "node", "--dir", dir.path, "--listen", listen, "--agents", agents,
            "--invite=false", "--log", logs.appendingPathComponent("node.log").path, "--stdin-tether",
        ]
        if let networkName { p.arguments! += ["--network-name", networkName] }
        if let scratch { p.arguments! += ["--scratch", scratch.path] }
        var env = ProcessInfo.processInfo.environment
        if let path { env["PATH"] = path }
        p.environment = env
        let tether = Pipe()
        p.standardInput = tether
        p.standardOutput = FileHandle.nullDevice
        p.standardError = crashLog()
        let started = Date()
        p.terminationHandler = { [weak self] ended in
            DispatchQueue.main.async { [weak self] in
                guard let self, self.process === ended else { return }
                self.ended(after: Date().timeIntervalSince(started), launch: launch)
            }
        }
        do {
            try p.run()
        } catch {
            onFailure(error.localizedDescription)
            return
        }
        process = p
        self.tether = tether
        if !linked { waitForLink(p, launch: launch) }
    }

    private func ended(after ran: TimeInterval, launch: UUID) {
        process = nil
        tether = nil
        guard launchID == launch else { return }
        if ran > 60 {
            backoff = 1
            failures = 0
        }
        failures += 1
        if !linked && failures >= 3 {
            onFailure("The Node stopped right after starting.")
            return
        }
        let delay = backoff
        backoff = min(backoff * 2, 30)
        DispatchQueue.main.asyncAfter(deadline: .now() + delay) { [weak self] in
            guard let self, self.launchID == launch, self.process == nil else { return }
            if self.serviceManaged() {
                self.start()
                return
            }
            self.spawn(for: launch)
        }
    }

    private func waitForLink(_ p: Process, launch: UUID) {
        DispatchQueue.global().async {
            let deadline = Date().addingTimeInterval(20)
            while p.isRunning && Date() < deadline {
                if let link = self.appKey() {
                    DispatchQueue.main.async {
                        guard self.launchID == launch, self.process === p, p.isRunning else { return }
                        self.open(link)
                    }
                    return
                }
                usleep(250_000)
            }
        }
    }

    /// appKey asks the Node for the identity this app uses only in memory.
    private func appKey() -> AppKey? {
        let p = Process()
        p.executableURL = binary
        p.arguments = ["app-key", "--dir", dir.path]
        let out = Pipe()
        p.standardOutput = out
        p.standardError = FileHandle.nullDevice
        do { try p.run() } catch { return nil }
        let data = out.fileHandleForReading.readDataToEndOfFile()
        p.waitUntilExit()
        guard p.terminationStatus == 0,
            let key = try? JSONDecoder().decode(AppKey.self, from: data),
            key.url.scheme == "http", key.url.host != nil, key.url.fragment == nil
        else { return nil }
        return key
    }

    /// healthReportsService checks the read-only health command to detect a
    /// background service running in dir even if no default plist was found.
    private func healthReportsService() -> Bool {
        let p = Process()
        p.executableURL = binary
        p.arguments = ["health", "--dir", dir.path, "--json"]
        let out = Pipe()
        p.standardOutput = out
        p.standardError = FileHandle.nullDevice
        do { try p.run() } catch { return false }
        let data = out.fileHandleForReading.readDataToEndOfFile()
        p.waitUntilExit()
        guard let health = try? JSONDecoder().decode(NodeHealth.self, from: data) else { return false }
        return health.running && health.runner == "service"
    }

    /// crashLog is where the Node's stderr goes: only what escapes its own
    /// log, such as a crash, so it is cut back rather than rotated.
    private func crashLog() -> FileHandle {
        let url = logs.appendingPathComponent("node.err")
        try? FileManager.default.createDirectory(at: logs, withIntermediateDirectories: true)
        let size = (try? FileManager.default.attributesOfItem(atPath: url.path)[.size] as? Int) ?? 0
        if size > 1 << 20 { try? FileManager.default.removeItem(at: url) }
        if !FileManager.default.fileExists(atPath: url.path) {
            FileManager.default.createFile(atPath: url.path, contents: nil, attributes: [.posixPermissions: 0o600])
        }
        guard let h = FileHandle(forWritingAtPath: url.path) else { return FileHandle.nullDevice }
        h.seekToEndOfFile()
        return h
    }
}
