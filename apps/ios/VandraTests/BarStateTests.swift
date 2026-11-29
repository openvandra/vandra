import XCTest
@testable import Vandra

final class BarStateTests: XCTestCase {
    private let state = #"{"area":"usage","projects":true,"panel":"closed","back":true,"forward":false,"update":true,"dark":false,"menu":[{"id":"providers","label":"Providers"},{"id":"scheme.dark","label":"Dark","group":"scheme","checked":true}]}"#

    func testReadsWhatThePageSays() {
        let read = BarState(json: state)
        XCTAssertEqual(read?.area, "usage")
        XCTAssertEqual(read?.projects, true)
        XCTAssertEqual(read?.panel, .closed)
        XCTAssertEqual(read?.menu.last, BarState.MenuItem(id: "scheme.dark", label: "Dark", group: "scheme", checked: true))
        XCTAssertNil(read?.pages)
        let pages = BarState(json: state.replacingOccurrences(of: #""panel":"closed","#,
                                                              with: #""panel":"closed","pages":{"count":3,"attention":true},"#))
        XCTAssertEqual(pages?.pages, BarState.Pages(count: 3, attention: true))
    }

    func testRefusesWhatIsNotOrIsTooLarge() {
        XCTAssertNil(BarState(json: "{}"))
        XCTAssertNil(BarState(json: state.replacingOccurrences(of: #""closed""#, with: #""wide""#)))
        for count in [-1, 1000] {
            XCTAssertNil(BarState(json: state.replacingOccurrences(of: #""panel":"closed","#,
                                                                   with: #""panel":"closed","pages":{"count":\#(count),"attention":false},"#)))
        }
        let many = (0..<17).map { #"{"id":"\#($0)","label":"x"}"# }.joined(separator: ",")
        XCTAssertNil(BarState(json: state.replacingOccurrences(of: #""menu":["#, with: #""menu":[\#(many),"#)))
        XCTAssertNil(BarState(json: String(repeating: " ", count: 9000) + state))
    }

    func testTellsThePageATap() {
        XCTAssertEqual(BarTap.area("devices").json, #"{"area":"devices","do":"area","kind":"bar"}"#)
        XCTAssertEqual(BarTap.menu("scheme.light").json, #"{"do":"menu","item":"scheme.light","kind":"bar"}"#)
    }
}
