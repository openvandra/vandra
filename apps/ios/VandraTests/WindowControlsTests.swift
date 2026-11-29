import UIKit
import XCTest
@testable import Vandra

final class WindowControlsTests: XCTestCase {
    func testWindowedRoomForTheButtons() {
        let safe = UIEdgeInsets(top: 32, left: 0, bottom: 20, right: 0)
        let cornered = UIEdgeInsets(top: 32, left: 66, bottom: 20, right: 9.5)
        XCTAssertEqual(WindowControls.inset(safe: safe, cornered: cornered), 66)
    }

    func testFullScreenOnlyCorners() {
        let safe = UIEdgeInsets(top: 86, left: 0, bottom: 20, right: 0)
        let cornered = UIEdgeInsets(top: 86, left: 9.5, bottom: 20, right: 9.5)
        XCTAssertEqual(WindowControls.inset(safe: safe, cornered: cornered), 0)
    }
}
