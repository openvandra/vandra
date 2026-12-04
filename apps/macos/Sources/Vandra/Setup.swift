import Foundation

/// Setup is the first launch's choice, made before the Node first starts:
/// start a new Network here, or join one. It runs the bundled vandra to
/// look for Nodes and to join; everything it calls back is on the main
/// queue.
final class Setup {
    let binary: URL
    let dir: URL
    /// force joins over a Network the directory is already in, dropping it.
    let force: Bool
    /// Called once the Node may start: on a new Network or the one joined.
    var onReady: (String?) -> Void = { _ in }

    private var joining: Process?
    private var code: ((Result<String, Error>) -> Void)?
    private var waiter: ((Result<Void, Error>) -> Void)?
    private var outcome: Result<Void, Error>?

    init(binary: URL, dir: URL, force: Bool = false) {
        self.binary = binary
        self.dir = dir
        self.force = force
    }

    /// needed says whether the Node has yet to be set up in dir.
    static func needed(dir: URL) -> Bool {
        !FileManager.default.fileExists(atPath: dir.appendingPathComponent("identity.json").path)
    }

    struct Failure: LocalizedError {
        let errorDescription: String?
    }

    /// discover reports the Nodes found on the local network as JSON.
    func discover(_ done: @escaping (Result<Any, Error>) -> Void) {
        let p = Process()
        p.executableURL = binary
        p.arguments = ["discover", "--json"]
        let out = Pipe()
        p.standardOutput = out
        p.standardError = FileHandle.nullDevice
        DispatchQueue.global().async {
            let result: Result<Any, Error>
            do {
                try p.run()
                let data = out.fileHandleForReading.readDataToEndOfFile()
                p.waitUntilExit()
                guard p.terminationStatus == 0 else { throw Failure(errorDescription: "looking failed") }
                result = .success(try JSONSerialization.jsonObject(with: data))
            } catch {
                result = .failure(error)
            }
            DispatchQueue.main.async { done(result) }
        }
    }

    /// start sets up a new Network: the Node makes one when it first runs.
    func start(name: String) {
        cancel()
        onReady(name)
    }

    /// join asks the Node at link to let this one in, telling code the code
    /// to show once known, or why it failed before.
    func join(link: String, code: @escaping (Result<String, Error>) -> Void) {
        cancel()
        outcome = nil
        self.code = code
        let p = Process()
        p.executableURL = binary
        p.arguments = ["join", "--dir", dir.path] + (force ? ["--force"] : []) + [link]
        let out = Pipe(), err = Pipe()
        p.standardOutput = out
        p.standardError = err
        p.standardInput = FileHandle.nullDevice
        var said = ""
        out.fileHandleForReading.readabilityHandler = { [weak self] h in
            guard let text = String(data: h.availableData, encoding: .utf8), !text.isEmpty else { return }
            DispatchQueue.main.async {
                said += text
                if let line = said.split(separator: "\n", omittingEmptySubsequences: false).dropLast().first(where: { $0.hasPrefix("Sign in: https://") }) {
                    self?.code?(.success(String(line.dropFirst("Sign in: ".count))))
                    self?.code = nil
                    return
                }
                if let range = said.range(of: #"Code: (\d{6})"#, options: .regularExpression) {
                    let digits = said[range].suffix(6)
                    self?.code?(.success(String(digits)))
                    self?.code = nil
                }
            }
        }
        p.terminationHandler = { [weak self] p in
            let reason = String(data: err.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8) ?? ""
            out.fileHandleForReading.readabilityHandler = nil
            DispatchQueue.main.async {
                guard let self, self.joining === p else { return }
                self.joining = nil
                self.finish(p.terminationStatus == 0
                    ? .success(())
                    : .failure(Failure(errorDescription: p.terminationStatus == Self.exitLocalNetwork
                        ? Self.localNetworkDenied : Self.reason(reason))))
            }
        }
        do {
            try p.run()
            joining = p
        } catch {
            finish(.failure(error))
        }
    }

    /// wait tells done once the join ends; once it succeeds, the Node starts.
    func wait(_ done: @escaping (Result<Void, Error>) -> Void) {
        if let outcome { return done(outcome) }
        waiter = done
    }

    func cancel() {
        guard let p = joining else { return }
        joining = nil
        p.terminate()
        finish(.failure(Failure(errorDescription: "cancelled")))
    }

    private func finish(_ result: Result<Void, Error>) {
        if case .failure(let error) = result {
            code?(.failure(error))
        }
        code = nil
        outcome = result
        waiter?(result)
        waiter = nil
        if case .success = result { onReady(nil) }
    }

    /// exitLocalNetwork is vandra join's status when a Node on the local
    /// network could not be reached at all: here, this app was not allowed
    /// onto the local network. The page knows localNetworkDenied by its text.
    static let exitLocalNetwork: Int32 = 3
    static let localNetworkDenied = "local network denied"

    /// reason is the error vandra printed, without its prefix.
    private static func reason(_ stderr: String) -> String {
        let line = stderr.split(separator: "\n").last.map(String.init) ?? "the join failed"
        return line.hasPrefix("vandra: ") ? String(line.dropFirst("vandra: ".count)) : line
    }
}
