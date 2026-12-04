import XCTest
@testable import Vandra

final class ShellMessageTests: XCTestCase {
    private func parse(_ body: Any) -> ShellMessage? {
        ShellMessage(body: body, mainFrame: true, scheme: "http", host: "127.0.0.1", port: Int(LocalOrigin.port))
    }

    func testAcceptsLocalMainFrameMessages() {
        XCTAssertEqual(parse(["kind": "view", "view": "workspace"]), .view(workspace: true))
        XCTAssertEqual(parse(["kind": "bar", "do": "read"]), .readBar)
        XCTAssertEqual(parse(["kind": "view", "view": "setup"]), .view(workspace: false))
        XCTAssertEqual(parse(["kind": "pair", "how": "scan"]), .pair(scan: true))
        XCTAssertEqual(parse(["kind": "pair", "how": "paste"]), .pair(scan: false))
        XCTAssertEqual(parse(["kind": "discover", "on": true]), .discover(on: true))
        XCTAssertEqual(parse(["kind": "discover", "on": false]), .discover(on: false))
    }

    func testRejectsOtherFramesAndOrigins() {
        for (mainFrame, scheme, host, port) in [
            (false, "http", "127.0.0.1", Int(LocalOrigin.port)),
            (true, "https", "127.0.0.1", Int(LocalOrigin.port)),
            (true, "http", "node.example.test", Int(LocalOrigin.port)),
            (true, "http", "127.0.0.1", 7999),
        ] {
            XCTAssertNil(ShellMessage(body: ["kind": "pair", "how": "scan"], mainFrame: mainFrame,
                                      scheme: scheme, host: host, port: port))
            XCTAssertNil(ShellMessage(body: ["kind": "bar", "do": "read"], mainFrame: mainFrame,
                                      scheme: scheme, host: host, port: port))
        }
    }

    func testRejectsMalformedBodies() {
        let bodies: [Any] = [
            "workspace", [], [:], ["kind": "view"], ["view": "workspace"],
            ["kind": "bar", "do": "other"], ["kind": "bar", "do": "read", "extra": "value"],
            ["kind": "deviceKey", "view": "workspace"], ["kind": "view", "view": "other"],
            ["kind": "view", "view": 1], ["kind": "view", "view": "workspace", "extra": "value"],
            ["kind": "pair", "how": "https://example.com/#/networks/x"], ["kind": "pair", "view": "scan"],
            ["kind": "discover", "on": 1], ["kind": "discover", "on": "true"], ["kind": "discover"],
            ["kind": "discover", "on": true, "extra": "value"], ["kind": "view", "on": true],
        ]
        for body in bodies { XCTAssertNil(parse(body)) }
    }
}
