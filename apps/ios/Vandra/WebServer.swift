import Foundation
import Network

final class WebServer {
    private let root: URL
    private let port: UInt16
    private let queue = DispatchQueue(label: "dev.vandra.ios.web")
    private var listener: NWListener?
    private var connections: [UUID: HTTPConnection] = [:]
    // Leave bounded room for asset bursts and speculative sockets.
    // Refusing a connection turns its pending module import into a failure.
    private static let connectionLimit = 64
    private var probe: URLSession?
    private var ready: (() -> Void)?
    private var failed: ((String) -> Void)?

    init(root: URL, port: UInt16 = LocalOrigin.port) {
        self.root = root
        self.port = port
    }

    deinit {
        listener?.cancel()
        probe?.invalidateAndCancel()
    }

    func start(ready: @escaping () -> Void, failed: @escaping (String) -> Void) {
        queue.async { [self] in
            self.ready = ready
            self.failed = failed
            listen()
        }
    }

    private func listen() {
        do {
            let parameters = NWParameters.tcp
            parameters.requiredLocalEndpoint = .hostPort(host: "127.0.0.1", port: NWEndpoint.Port(rawValue: port)!)
            let listener = try NWListener(using: parameters)
            self.listener = listener
            listener.stateUpdateHandler = { [weak self, weak listener] state in
                guard let self, self.listener === listener else { return }
                switch state {
                case .ready:
                    if let ready = self.ready { DispatchQueue.main.async(execute: ready) }
                case .waiting(let error), .failed(let error):
                    self.stopListening()
                    let message: String
                    if case .posix(.EADDRINUSE) = error {
                        message = "Port \(self.port) is in use. Close the app using it, then reopen Vandra."
                    } else {
                        message = "The local web server could not start. Close and reopen Vandra."
                    }
                    DispatchQueue.main.async { self.failed?(message) }
                default: break
                }
            }
            listener.newConnectionHandler = { [weak self, weak listener] connection in
                guard let self, self.listener === listener, self.connections.count < Self.connectionLimit else {
                    connection.cancel()
                    return
                }
                let id = UUID()
                let request = HTTPConnection(connection: connection, root: self.root, queue: self.queue)
                self.connections[id] = request
                request.start { [weak self] in self?.connections.removeValue(forKey: id) }
            }
            listener.start(queue: queue)
        } catch {
            DispatchQueue.main.async {
                self.failed?("The local web server could not start on port \(self.port). Close the app using it, then reopen Vandra.")
            }
        }
    }

    func suspend() {
        queue.async { [self] in
            Array(connections.values).forEach { $0.close() }
        }
    }

    /// Probe HTTP on return; a listener state alone does not prove it serves.
    func checkServing() {
        queue.async { [self] in
            guard probe == nil else { return }
            let configuration = URLSessionConfiguration.ephemeral
            configuration.timeoutIntervalForRequest = 2
            configuration.timeoutIntervalForResource = 2
            let session = URLSession(configuration: configuration)
            probe = session
            var request = URLRequest(url: URL(string: "http://127.0.0.1:\(port)/")!)
            request.httpMethod = "HEAD"
            session.dataTask(with: request) { [weak self] _, response, error in
                self?.queue.async { [weak self] in
                    guard let self, self.probe === session else { return }
                    self.probe = nil
                    session.finishTasksAndInvalidate()
                    guard error != nil || (response as? HTTPURLResponse)?.statusCode != 200 else { return }
                    self.restartListening()
                }
            }.resume()
        }
    }

    private func restartListening() {
        guard let listener else { return listen() }
        // Cancellation releases the bound socket asynchronously. Wait before
        // binding the replacement to the same origin.
        listener.stateUpdateHandler = { [weak self, weak listener] state in
            guard let self, self.listener === listener else { return }
            if case .cancelled = state {
                self.listener = nil
                self.listen()
            }
        }
        Array(connections.values).forEach { $0.close() }
        listener.cancel()
    }

    func stop() {
        queue.async { [self] in
            probe?.invalidateAndCancel()
            probe = nil
            stopListening()
        }
    }

    private func stopListening() {
        listener?.cancel()
        listener = nil
        let active = Array(connections.values)
        active.forEach { $0.close() }
    }
}
