import XCTest
@testable import Vandra

final class OpenRouteTests: XCTestCase {
    func testALinkGoesToThePageAsItIs() throws {
        let url = try XCTUnwrap(openRoute("https://node.test/#/networks/x?key=é "))
        XCTAssertEqual(url.absoluteString, "\(LocalOrigin.url.absoluteString)#/open/https%3A%2F%2Fnode.test%2F%23%2Fnetworks%2Fx%3Fkey%3D%C3%A9%20")
        XCTAssertNil(openRoute(""))
        XCTAssertNil(openRoute(String(repeating: "a", count: 4097)))
    }
}
