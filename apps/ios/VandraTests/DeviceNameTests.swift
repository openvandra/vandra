import XCTest
@testable import Vandra

final class DeviceNameTests: XCTestCase {
    func testNamesThePhoneToThePageAsAString() {
        XCTAssertEqual(DeviceName.script("a\"b\\c</script>"), #"window.vandraDevice = "a\"b\\c<\/script>";"#)
    }
}
