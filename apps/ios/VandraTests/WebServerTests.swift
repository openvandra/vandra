import Darwin
import XCTest
import WebKit
@testable import Vandra

final class WebServerTests: XCTestCase {
    func testChunkBurstAndDisconnectedClientsReleaseTheirSlots() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }
        let body = Data(repeating: 120, count: 256 * 1024)
        try body.write(to: root.appendingPathComponent("chunk.js"))
        try Data("index".utf8).write(to: root.appendingPathComponent("index.html"))
        let server = WebServer(root: root, port: 47879)
        let ready = expectation(description: "listening")
        var onReady = { ready.fulfill() }
        server.start(ready: { onReady() }, failed: { XCTFail($0) })
        wait(for: [ready], timeout: 5)

        // Connect the entire burst before sending headers. Requests beyond
        // the handling limit must wait and still receive their complete body.
        let sockets = try (0..<33).map { _ in try connect() }
        let request = Array("GET /chunk.js HTTP/1.1\r\nHost: localhost\r\n\r\n".utf8)
        for socket in sockets {
            XCTAssertEqual(Darwin.send(socket, request, request.count, 0), request.count)
        }
        for socket in sockets {
            let response = read(socket)
            Darwin.close(socket)
            let separator = try XCTUnwrap(response.range(of: Data("\r\n\r\n".utf8)))
            XCTAssertEqual(response[separator.upperBound...], body)
        }

        for _ in 0..<100 {
            let socket = try connect()
            let partial = Array("GET /chunk.js HTTP/1.1\r\n".utf8)
            _ = Darwin.send(socket, partial, partial.count, 0)
            Darwin.shutdown(socket, SHUT_WR)
            XCTAssertTrue(read(socket).isEmpty)
            Darwin.close(socket)
        }
        let afterDisconnects = try connect()
        _ = Darwin.send(afterDisconnects, request, request.count, 0)
        XCTAssertTrue(read(afterDisconnects).starts(with: Data("HTTP/1.1 200 OK".utf8)))
        Darwin.close(afterDisconnects)

        let idle = try (0..<16).map { _ in try connect() }
        let firstWaiting = try connect()
        let secondWaiting = try connect()
        let partial = Array("GET /chunk.js HTTP/1.1\r\n".utf8)
        _ = Darwin.send(firstWaiting, partial, partial.count, 0)
        _ = Darwin.send(secondWaiting, request, request.count, 0)
        assertWaiting(secondWaiting)

        // Free one slot. FIFO admission must give it to the incomplete first
        // request, leaving the complete second request waiting behind it.
        Darwin.shutdown(idle[0], SHUT_WR)
        XCTAssertTrue(read(idle[0]).isEmpty)
        Darwin.close(idle[0])
        assertWaiting(secondWaiting)
        let rest = Array("Host: localhost\r\n\r\n".utf8)
        _ = Darwin.send(firstWaiting, rest, rest.count, 0)
        for socket in [firstWaiting, secondWaiting] {
            let response = read(socket)
            let separator = try XCTUnwrap(response.range(of: Data("\r\n\r\n".utf8)))
            XCTAssertEqual(response[separator.upperBound...], body)
            Darwin.close(socket)
        }
        server.suspend()
        for socket in idle.dropFirst() {
            XCTAssertTrue(read(socket).isEmpty)
            Darwin.close(socket)
        }
        let socket = try connect()
        defer { Darwin.close(socket) }
        _ = Darwin.send(socket, request, request.count, 0)
        let response = read(socket)
        XCTAssertTrue(response.starts(with: Data("HTTP/1.1 200 OK".utf8)))
        let restarted = expectation(description: "unhealthy listener replaced")
        onReady = { restarted.fulfill() }
        try FileManager.default.removeItem(at: root.appendingPathComponent("index.html"))
        server.checkServing()
        wait(for: [restarted], timeout: 10)
        try Data("index".utf8).write(to: root.appendingPathComponent("index.html"))

        let recovered = expectation(description: "serving again")
        onReady = { recovered.fulfill() }
        server.stop()
        server.checkServing()
        wait(for: [recovered], timeout: 10)
        let resumed = try connect()
        _ = Darwin.send(resumed, request, request.count, 0)
        XCTAssertTrue(read(resumed).starts(with: Data("HTTP/1.1 200 OK".utf8)))
        Darwin.close(resumed)
        server.stop()
    }

    @MainActor
    func testWebKitImportsChunkBurst() async throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }
        try Data("<html></html>".utf8).write(to: root.appendingPathComponent("index.html"))
        for index in 0..<33 {
            let script = "export default \(index);/*" + String(repeating: "x", count: 256 * 1024) + "*/"
            try Data(script.utf8).write(to: root.appendingPathComponent("chunk\(index).js"))
        }
        let server = WebServer(root: root, port: 47880)
        defer { server.stop() }
        let ready = expectation(description: "listening")
        server.start(ready: { ready.fulfill() }, failed: { XCTFail($0) })
        await fulfillment(of: [ready], timeout: 5)
        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .nonPersistent()
        let web = WKWebView(frame: .zero, configuration: configuration)
        let loaded = expectation(description: "loaded")
        let navigation = Loaded { loaded.fulfill() }
        web.navigationDelegate = navigation
        web.load(URLRequest(url: URL(string: "http://127.0.0.1:47880/")!))
        await fulfillment(of: [loaded], timeout: 10)
        let result = try await web.callAsyncJavaScript(
            "return await Promise.all(Array.from({length:33}, (_,i) => import('/chunk'+i+'.js').then(m => m.default)))",
            arguments: [:], in: nil, contentWorld: .page)
        XCTAssertEqual(result as? [Int], Array(0..<33))
        withExtendedLifetime(navigation) {}
    }

    private func connect() throws -> Int32 {
        let fd = Darwin.socket(AF_INET, SOCK_STREAM, 0)
        var timeout = timeval(tv_sec: 5, tv_usec: 0)
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &timeout, socklen_t(MemoryLayout.size(ofValue: timeout)))
        var address = sockaddr_in()
        address.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        address.sin_family = sa_family_t(AF_INET)
        address.sin_port = UInt16(47879).bigEndian
        address.sin_addr.s_addr = inet_addr("127.0.0.1")
        let result = withUnsafePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.connect(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        guard result == 0 else {
            Darwin.close(fd)
            throw POSIXError(.ECONNREFUSED)
        }
        return fd
    }

    private func assertWaiting(_ socket: Int32) {
        var pending = pollfd(fd: socket, events: Int16(POLLIN), revents: 0)
        XCTAssertEqual(Darwin.poll(&pending, 1, 200), 0, "Queued connection responded or closed before its turn")
    }

    private func read(_ socket: Int32) -> Data {
        var response = Data()
        var buffer = [UInt8](repeating: 0, count: 64 * 1024)
        while true {
            let count = Darwin.recv(socket, &buffer, buffer.count, 0)
            if count <= 0 {
                if count < 0 { XCTAssertNotEqual(errno, EAGAIN, "Connection did not finish before the deadline") }
                break
            }
            response.append(contentsOf: buffer.prefix(count))
        }
        return response
    }
}

private final class Loaded: NSObject, WKNavigationDelegate {
    private let loaded: () -> Void
    init(_ loaded: @escaping () -> Void) { self.loaded = loaded }
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) { loaded() }
}
