import XCTest
@testable import Vandra

@MainActor
final class VerticalBarTests: XCTestCase {
    func testTheFootIsWhereTheLastCapsuleEnds() throws {
        guard #available(iOS 27.1, *) else { throw XCTSkip("No vertical bar before iOS 27.1.") }
        // A 38pt button in a 48pt wide bar: its capsule 5pt past it below.
        let foot = CGRect(x: 399, y: 611, width: 38, height: 38)
        XCTAssertEqual(VerticalBar.footInset(viewHeight: 678, foot: foot, barWidth: 48), 24)
    }

    func testNoneBeforeTheBarIsLaidOut() throws {
        guard #available(iOS 27.1, *) else { throw XCTSkip("No vertical bar before iOS 27.1.") }
        XCTAssertNil(VerticalBar.footInset(viewHeight: 678, foot: .zero, barWidth: 48))
        XCTAssertNil(VerticalBar.footInset(viewHeight: 678, foot: CGRect(x: 0, y: 0, width: 38, height: 38), barWidth: 0))
    }
}
