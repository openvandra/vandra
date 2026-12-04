import XCTest
@testable import Vandra

final class BarEdgeNoticeTests: XCTestCase {
    func testAnswersARequestEvenAfterTheInitialNoticeWasMissed() {
        var notice = BarEdgeNotice()
        _ = notice.message(edge: "trailing")
        XCTAssertNil(notice.message(edge: "trailing"))
        XCTAssertEqual(notice.message(edge: "trailing", requested: true),
                       #"{"edge":"trailing","kind":"verticalBar"}"#)
        XCTAssertEqual(notice.message(edge: "none"),
                       #"{"edge":"none","kind":"verticalBar"}"#)
    }

    func testANewPageGetsTheEdgeAgain() {
        var notice = BarEdgeNotice()
        _ = notice.message(edge: "leading")
        notice = BarEdgeNotice()
        XCTAssertNotNil(notice.message(edge: "leading"))
    }
}
