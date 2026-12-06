import XCTest
@testable import Vandra

final class PageLogTests: XCTestCase {
    // Any app on the phone can post the notification that writes to it:
    // asked over and over, the log stays bounded and the app's own.
    func testStaysBoundedAndPrivateWhenAskedOverAndOver() throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: dir) }
        let log = PageLog(logs: dir)
        let state = "state " + String(repeating: "x", count: 3000)
        for _ in 0..<800 { log.write(state) }
        let attributes = try FileManager.default.attributesOfItem(atPath: log.url.path)
        XCTAssertLessThanOrEqual(try XCTUnwrap(attributes[.size] as? Int), (1 << 20) + 3100)
        XCTAssertEqual(attributes[.posixPermissions] as? Int, 0o600)
        XCTAssertTrue(try String(contentsOf: log.url, encoding: .utf8).hasSuffix(state + "\n"))
    }
}
