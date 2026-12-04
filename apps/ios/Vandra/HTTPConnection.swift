import Foundation
import Network

final class HTTPConnection {
    private static let headerLimit = 16 * 1024
    private static let chunkSize = 64 * 1024
    private let connection: NWConnection
    private let root: URL
    private let queue: DispatchQueue
    private var header = Data()
    private var file: FileHandle?
    private var finished: (() -> Void)?
    private var timeout: DispatchWorkItem?

    init(connection: NWConnection, root: URL, queue: DispatchQueue) {
        self.connection = connection
        self.root = root
        self.queue = queue
    }

    func start(finished: @escaping () -> Void) {
        self.finished = finished
        connection.stateUpdateHandler = { [weak self] state in
            if case .waiting = state { self?.close() }
            if case .failed = state { self?.close() }
            if case .cancelled = state { self?.close() }
        }
        let timeout = DispatchWorkItem { [weak self] in self?.close() }
        self.timeout = timeout
        queue.asyncAfter(deadline: .now() + 30, execute: timeout)
        connection.start(queue: queue)
        receive()
    }

    func close() {
        guard let finished else { return }
        self.finished = nil
        timeout?.cancel()
        timeout = nil
        try? file?.close()
        file = nil
        connection.cancel()
        finished()
    }

    private func receive() {
        connection.receive(minimumIncompleteLength: 1, maximumLength: Self.headerLimit - header.count) { [weak self] data, _, complete, error in
            guard let self, self.finished != nil else { return }
            if let data { self.header.append(data) }
            if let end = self.header.range(of: Data("\r\n\r\n".utf8)) {
                self.respond(to: self.header[..<end.lowerBound])
            } else if self.header.count >= Self.headerLimit {
                self.send(status: "431 Request Header Fields Too Large")
            } else if complete || error != nil {
                self.close()
            } else {
                self.receive()
            }
        }
    }

    private func respond(to header: Data) {
        guard let text = String(data: header, encoding: .utf8),
              let line = text.components(separatedBy: "\r\n").first else {
            return send(status: "400 Bad Request")
        }
        let parts = line.split(separator: " ", omittingEmptySubsequences: false)
        guard parts.count == 3, parts[2] == "HTTP/1.1" || parts[2] == "HTTP/1.0" else {
            return send(status: "400 Bad Request")
        }
        guard parts[0] == "GET" || parts[0] == "HEAD" else {
            return send(status: "405 Method Not Allowed", headers: "Allow: GET, HEAD\r\n")
        }
        let target = String(parts[1])
        guard WebPath.resolve(target, within: root) != nil else { return send(status: "400 Bad Request") }
        guard let url = WebPath.file(target, within: root),
              let file = try? FileHandle(forReadingFrom: url),
              let size = try? file.seekToEnd() else { return send(status: "404 Not Found") }
        self.file = file
        do { try file.seek(toOffset: 0) } catch { return close() }
        let cache = url.lastPathComponent == "index.html" ? "Cache-Control: no-cache\r\n" : ""
        let headers = "Content-Type: \(ContentType.forFile(url))\r\n" + cache
        send(status: "200 OK", length: size, headers: headers, body: parts[0] == "GET")
    }

    private func send(status: String, length: UInt64 = 0, headers: String = "", body: Bool = false) {
        header.removeAll(keepingCapacity: false)
        let response = "HTTP/1.1 \(status)\r\nContent-Length: \(length)\r\nConnection: close\r\n\(headers)\r\n"
        connection.send(content: Data(response.utf8), completion: .contentProcessed { [weak self] error in
            guard let self, self.finished != nil else { return }
            if error != nil || !body { self.close() } else { self.sendFile() }
        })
    }

    private func sendFile() {
        guard finished != nil, let file else { return }
        do {
            guard let data = try file.read(upToCount: Self.chunkSize), !data.isEmpty else { return close() }
            connection.send(content: data, completion: .contentProcessed { [weak self] error in
                if error != nil { self?.close() } else { self?.sendFile() }
            })
        } catch { close() }
    }
}
