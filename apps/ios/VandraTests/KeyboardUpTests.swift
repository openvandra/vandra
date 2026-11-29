import XCTest
@testable import Vandra

final class KeyboardUpTests: XCTestCase {
    private let view = CGRect(x: 0, y: 0, width: 382, height: 678)
    private let shown = CGRect(x: 0, y: 305, width: 466, height: 373)
    private let away = CGRect(x: 0, y: 678, width: 466, height: 373)

    func testUpWhileItCoversDownOnceGone() {
        var keyboard = KeyboardUp()
        XCTAssertTrue(keyboard.moves(to: shown, over: view))
        XCTAssertTrue(keyboard.up)
        XCTAssertFalse(keyboard.moves(to: away, over: view))
        XCTAssertTrue(keyboard.up)
        XCTAssertTrue(keyboard.gone())
        XCTAssertFalse(keyboard.up)
    }

    func testStaysUpWhenAHideEndsAfterItCameBack() {
        var keyboard = KeyboardUp()
        _ = keyboard.moves(to: shown, over: view)
        _ = keyboard.moves(to: away, over: view)
        _ = keyboard.moves(to: shown, over: view)
        XCTAssertFalse(keyboard.gone())
        XCTAssertTrue(keyboard.up)
    }
}
