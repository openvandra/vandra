import Foundation
import Network

/// LanDiscovery looks for Nodes advertising on the local network until it
/// is stopped, telling onChange each list it has, on the main queue.
final class LanDiscovery {
    private static let service = "_vandra._tcp"
    private static let maxFound = 32
    /// How long finding a Node's port may take before it is let go.
    private static let resolveTimeout: TimeInterval = 10

    private struct Seen {
        var txt: [String: Data]
        var port: Int?
        var resolved: [UInt32] = []
        var connection: NWConnection?
    }

    private let onChange: ([FoundNode]) -> Void
    private let browser = NWBrowser(for: .bonjourWithTXTRecord(type: service, domain: nil), using: .tcp)
    private var seen: [String: Seen] = [:]
    private var order: [String] = []
    private var found: [String: FoundNode] = [:]
    private var stopped = false

    init(onChange: @escaping ([FoundNode]) -> Void) {
        self.onChange = onChange
    }

    func start() {
        browser.browseResultsChangedHandler = { [weak self] results, _ in self?.browsed(results) }
        browser.start(queue: .main)
    }

    func stop() {
        guard !stopped else { return }
        stopped = true
        browser.cancel()
        for s in seen.values { s.connection?.cancel() }
        seen.removeAll()
        order.removeAll()
        found.removeAll()
    }

    private func browsed(_ results: Set<NWBrowser.Result>) {
        guard !stopped else { return }
        var now: [String: (NWEndpoint, [String: Data])] = [:]
        for result in results {
            guard case let .service(name, _, _, _) = result.endpoint, now[name] == nil else { continue }
            var txt: [String: Data] = [:]
            if case let .bonjour(record) = result.metadata {
                for (k, v) in record.dictionary { txt[k] = Data(v.utf8) }
            }
            now[name] = (result.endpoint, txt)
        }
        for name in order where now[name] == nil { lost(name) }
        for (name, (endpoint, txt)) in now {
            if var s = seen[name] {
                guard s.txt != txt else { continue }
                s.txt = txt
                seen[name] = s
                update(name)
            } else if seen.count < Self.maxFound {
                seen[name] = Seen(txt: txt)
                order.append(name)
                resolve(name, endpoint)
            }
        }
    }

    /// resolve opens a connection to the Node only to learn its IPv4
    /// address and port, as an advertisement's TXT entries carry no port.
    private func resolve(_ name: String, _ endpoint: NWEndpoint) {
        let params = NWParameters.tcp
        (params.defaultProtocolStack.internetProtocol as? NWProtocolIP.Options)?.version = .v4
        let connection = NWConnection(to: endpoint, using: params)
        seen[name]?.connection = connection
        connection.stateUpdateHandler = { [weak self, weak connection] state in
            guard let self, let connection, self.seen[name]?.connection === connection else { return }
            switch state {
            case .ready:
                if case let .hostPort(host, port)? = connection.currentPath?.remoteEndpoint {
                    self.seen[name]?.port = Int(port.rawValue)
                    if case let .ipv4(addr) = host {
                        self.seen[name]?.resolved = [addr.rawValue.reduce(0) { $0 << 8 | UInt32($1) }]
                    }
                }
                self.done(name)
            case .failed, .cancelled: self.done(name)
            default: break
            }
        }
        connection.start(queue: .main)
        DispatchQueue.main.asyncAfter(deadline: .now() + Self.resolveTimeout) { [weak self, weak connection] in
            guard let self, let connection, self.seen[name]?.connection === connection else { return }
            self.done(name)
        }
    }

    private func done(_ name: String) {
        seen[name]?.connection?.cancel()
        seen[name]?.connection = nil
        update(name)
    }

    private func update(_ name: String) {
        guard !stopped, let s = seen[name], let port = s.port else { return }
        let node = FoundNode.from(s.txt, port: port, resolved: s.resolved, local: LocalNetworks.current())
        guard found[name] != node else { return }
        found[name] = node
        changed()
    }

    private func lost(_ name: String) {
        seen.removeValue(forKey: name)?.connection?.cancel()
        order.removeAll { $0 == name }
        if found.removeValue(forKey: name) != nil { changed() }
    }

    private func changed() {
        onChange(order.compactMap { found[$0] })
    }
}
