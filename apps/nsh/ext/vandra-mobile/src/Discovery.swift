import Foundation
import Network

typealias DiscoveryAnswer = @convention(c) (UnsafePointer<CChar>?, Int32) -> Void

@MainActor
private final class DiscoverySession {
    static var current: DiscoverySession?
    private let answer: DiscoveryAnswer
    private let browser = NWBrowser(for: .bonjourWithTXTRecord(type: "_vandra._tcp", domain: nil), using: .tcp)
    private var connections: [String: NWConnection] = [:]
    private var results: [String: [String: String]] = [:]
    private var seen = Set<String>()
    private var finished = false
    init(_ answer: @escaping DiscoveryAnswer) { self.answer = answer }
    func start() {
        browser.browseResultsChangedHandler = { [weak self] results, _ in
            DispatchQueue.main.async { self?.found(results) }
        }
        browser.stateUpdateHandler = { [weak self] state in
            DispatchQueue.main.async {
                if case .failed = state { self?.finish(code: 1) }
                if case .waiting = state { self?.finish(code: 1) }
            }
        }
        browser.start(queue: .main)
        DispatchQueue.main.asyncAfter(deadline: .now() + 5) { [weak self] in self?.finish() }
    }
    func finish(code: Int32 = 0) {
        guard !finished else { return }
        finished = true
        browser.cancel()
        for connection in connections.values { connection.cancel() }
        connections.removeAll()
        DiscoverySession.current = nil
        let values = results.keys.sorted().compactMap { results[$0] }
        guard code == 0, let bytes = try? JSONSerialization.data(withJSONObject: values),
              bytes.count <= 64 * 1024, let text = String(data: bytes, encoding: .utf8) else {
            answer(nil, 1); return
        }
        text.withCString { answer($0, 0) }
    }
    private func found(_ found: Set<NWBrowser.Result>) {
        guard !finished else { return }
        for entry in found {
            guard seen.count < 32,
                  case .service(let name, _, _, _) = entry.endpoint,
                  name.utf8.count <= 255, !seen.contains(name),
                  case .bonjour(let record) = entry.metadata else { continue }
            var fields: [String: String] = [:]
            for key in ["v", "net", "key", "name", "network", "addrs"] {
                if let value = record.dictionary[key], value.utf8.count <= 1024 { fields[key] = value }
            }
            guard fields["v"] == "1", fields["net"]?.utf8.count == 64,
                  fields["key"]?.utf8.count == 64 else { continue }
            guard let net = fields["net"], discoveryAdmits(net) else { continue }
            seen.insert(name)
            let parameters = NWParameters.tcp
            (parameters.defaultProtocolStack.internetProtocol as? NWProtocolIP.Options)?.version = .v4
            let connection = NWConnection(to: entry.endpoint, using: parameters)
            connections[name] = connection
            connection.stateUpdateHandler = { [weak self, weak connection, fields] state in
                DispatchQueue.main.async {
                guard let self, let connection, !self.finished else { return }
                switch state {
                case .ready:
                    if case .hostPort(let host, let port)? = connection.currentPath?.remoteEndpoint,
                       case .ipv4(let address) = host {
                        var result = fields
                        result["resolved"] = address.rawValue.map(String.init).joined(separator: ".")
                        result["port"] = String(port.rawValue)
                        self.results[name] = result
                    }
                    self.connections.removeValue(forKey: name)
                    connection.cancel()
                case .failed, .cancelled:
                    self.connections.removeValue(forKey: name)
                default: break
                }
                }
            }
            connection.start(queue: .main)
        }
    }
}

@_cdecl("vandra_discovery_start")
func vandraDiscoveryStart(_ answer: @escaping DiscoveryAnswer) {
    DispatchQueue.main.async {
        guard DiscoverySession.current == nil else { answer(nil, 1); return }
        let session = DiscoverySession(answer)
        DiscoverySession.current = session
        session.start()
    }
}
@_cdecl("vandra_discovery_cancel")
func vandraDiscoveryCancel() {
    DispatchQueue.main.async { DiscoverySession.current?.finish() }
}

// Only the app itself resolves an everyday Node; test and probe hosts see
// just the disposable Network they name. Datagram discovery asks the same.
func discoveryAdmits(_ net: String) -> Bool {
    if ["org.openvandra.vandra", "org.openvandra.preview"].contains(Bundle.main.bundleIdentifier ?? "") { return true }
    guard let expected = ProcessInfo.processInfo.environment["VANDRA_NSH_TEST_DISCOVERY_NETWORK"],
          expected.utf8.count == 64 else { return false }
    return net == expected
}
@_cdecl("vandra_discovery_admits")
func vandraDiscoveryAdmits(_ net: UnsafePointer<CChar>) -> Bool {
    discoveryAdmits(String(cString: net))
}
