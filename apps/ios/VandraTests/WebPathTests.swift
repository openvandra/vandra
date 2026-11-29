import XCTest
@testable import Vandra

final class WebPathTests: XCTestCase {
    func testResolvesStaticFilesAndSPARoutes() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }
        let index = root.appendingPathComponent("index.html")
        let script = root.appendingPathComponent("client.js")
        try Data("<html></html>".utf8).write(to: index)
        try Data("export {}".utf8).write(to: script)
        XCTAssertEqual(WebPath.file("/", within: root), index.resolvingSymlinksInPath())
        XCTAssertEqual(WebPath.file("/client.js?v=1", within: root), script.resolvingSymlinksInPath())
        XCTAssertEqual(WebPath.file("/sessions/new", within: root), index.resolvingSymlinksInPath())
        XCTAssertNil(WebPath.file("/missing.js", within: root))
        XCTAssertNil(WebPath.file("/missing.png", within: root))
    }

    func testRejectsTraversalAndMalformedPathsBeforeSPAFallback() throws {
        let base = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        let root = base.appendingPathComponent("web")
        let sibling = base.appendingPathComponent("web-other")
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        try FileManager.default.createDirectory(at: sibling, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: base) }
        try FileManager.default.createSymbolicLink(at: root.appendingPathComponent("escape"), withDestinationURL: sibling)
        for target in [
            "/../secret", "/%2e%2e/secret", "/nested/%2e%2e/secret", "/%2e%2e%2fsecret",
            "/escape/secret", "//other/path", "http://other/path", "relative", "/bad%", "/%00",
            "/..\\secret", "/%5csecret",
        ] {
            XCTAssertNil(WebPath.resolve(target, within: root), target)
            XCTAssertNil(WebPath.file(target, within: root), target)
        }
    }
}
