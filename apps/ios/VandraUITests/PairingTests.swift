import XCTest

final class PairingTests: XCTestCase {
    @MainActor
    func testPairsByPastedLink() throws {
        let env = ProcessInfo.processInfo.environment
        guard let invite = env["VANDRA_INVITE"] ?? env["TEST_RUNNER_VANDRA_INVITE"], !invite.isEmpty else {
            throw XCTSkip("Set TEST_RUNNER_VANDRA_INVITE to exercise pairing.")
        }
        let seconds = env["VANDRA_APPROVE_TIMEOUT"] ?? env["TEST_RUNNER_VANDRA_APPROVE_TIMEOUT"] ?? "180"
        guard let timeout = TimeInterval(seconds), timeout.isFinite, timeout > 0 else {
            return XCTFail("VANDRA_APPROVE_TIMEOUT must be a positive number of seconds.")
        }
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launch()
        let pair = app.navigationBars.buttons["Pair"]
        XCTAssertTrue(pair.waitForExistence(timeout: 15))
        XCTAssertTrue(pair.wait(for: \.isEnabled, toEqual: true, timeout: 15))
        pair.tap()
        // The Pair menu and the unpaired page both offer it; either pastes.
        app.buttons["Paste link"].firstMatch.tap()
        let alert = app.alerts["Pair with a Node"]
        XCTAssertTrue(alert.waitForExistence(timeout: 5))
        let field = alert.secureTextFields.firstMatch
        field.tap()
        field.typeText(invite)
        alert.buttons["Pair"].tap()
        XCTAssertTrue(alert.waitForNonExistence(timeout: 10))

        let web = app.webViews.firstMatch
        var printedCode = false
        let paired = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in
            guard web.exists else { return false }
            let waiting = web.staticTexts["Waiting for approval"].exists
            if waiting && !printedCode, let code = self.pairingCode(in: web) {
                print("VANDRA_PAIRING_CODE \(code)")
                printedCode = true
            }
            let unpaired = web.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "This browser is not paired")).firstMatch
            // This control belongs to Workspace, including its phone header;
            // where the phone has a vertical bar (the iPhone Duo), the bar's.
            let workspace = web.buttons.matching(identifier: "Toggle Sidebar").allElementsBoundByIndex.contains { $0.isHittable }
                || app.toolbars.buttons["Projects"].isHittable
            return workspace && !unpaired.exists && !waiting
                && !self.codeReadout(in: web).exists && app.alerts.count == 0
        }, object: nil)
        wait(for: [paired], timeout: timeout)
        XCTAssertTrue(app.navigationBars.firstMatch.waitForNonExistence(timeout: 5))
        let attachment = XCTAttachment(screenshot: app.screenshot())
        attachment.name = "workspace"
        attachment.lifetime = .keepAlways
        add(attachment)
    }

    @MainActor
    private func codeReadout(in web: XCUIElement) -> XCUIElement {
        // The code is a picture labelled "Pairing code: 1 2 3 4 5 6".
        web.descendants(matching: .any).matching(NSPredicate(format: "label BEGINSWITH %@", "Pairing code")).firstMatch
    }

    @MainActor
    private func pairingCode(in web: XCUIElement) -> String? {
        let output = codeReadout(in: web)
        let codes = web.staticTexts.matching(NSPredicate(format: "label MATCHES %@", "[0-9]{3}\\s?[0-9]{3}"))
        var texts = codes.allElementsBoundByIndex.map { $0.label }
        if output.exists {
            texts += [output.value as? String, output.label].compactMap { $0 }
        }
        for text in texts {
            let digits = text.filter(\.isNumber)
            if digits.range(of: "^[0-9]{6}$", options: .regularExpression) != nil { return digits }
        }
        return nil
    }
}
