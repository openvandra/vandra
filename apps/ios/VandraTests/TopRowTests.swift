import XCTest
@testable import Vandra

final class TopRowTests: XCTestCase {
    func testTheBarsRowInsideTheTopBandTakesThePagesTopRow() {
        let row = TopRow.within(bar: CGRect(x: 16, y: 24, width: 509, height: 48), width: 669, safeTop: 82)
        XCTAssertEqual(row, TopRow(top: 24, height: 48, start: 16, end: 144))
    }

    func testNoneWhereTheBarsRowIsUnderTheSafeArea() {
        // A phone's: the bar's row starts under the status bar.
        XCTAssertNil(TopRow.within(bar: CGRect(x: 0, y: 62, width: 402, height: 44), width: 402, safeTop: 62))
        XCTAssertNil(TopRow.within(bar: .zero, width: 402, safeTop: 0))
    }
}
