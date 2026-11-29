import Foundation
import Network

final class WebServer {
    private let root: URL
    private let queue = DispatchQueue(label: "dev.vandra.ios.web")
    private var listener: NWListener?
    private var connections: [UUID: HTTPConnection] = [:]
    private static let connectionLimit = 16

    init(root: URL) { self.root = root }

    func start(ready: @escaping () -> Void, failed: @escaping (String) -> Void) {
        do {
            let parameters = NWParameters.tcp
            parameters.requiredLocalEndpoint = .hostPort(host: "127.0.0.1", port: NWEndpoint.Port(rawValue: LocalOrigin.port)!)
            let listener = try NWListener(using: parameters)
            self.listener = listener
            listener.stateUpdateHandler = { [weak self] state in
                switch state {
                case .ready: DispatchQueue.main.async(execute: ready)
                case .waiting(let error), .failed(let error):
                    self?.stop()
                    let message: String
                    if case .posix(.EADDRINUSE) = error {
                        message = "Port \(LocalOrigin.port) is in use. Close the app using it, then reopen Vandra."
                    } else {
                        message = "The local web server could not start. Close and reopen Vandra."
                    }
                    DispatchQueue.main.async { failed(message) }
                default: break
                }
            }
            listener.newConnectionHandler = { [weak self] connection in
                guard let self, self.connections.count < Self.connectionLimit else {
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
            failed("The local web server could not start on port \(LocalOrigin.port). Close the app using it, then reopen Vandra.")
        }
    }

    private func stop() {
        listener?.cancel()
        let active = Array(connections.values)
        active.forEach { $0.close() }
    }
}
