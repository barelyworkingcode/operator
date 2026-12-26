import XCTest

/// Screenshots at large and accessibility text sizes, light and dark, for review; then the system accessibility
/// audit, whose findings are attached (not failed on) so one run lists them all.
/// Against a dev node when OP_APP_DEV_LINK is set, else with no chief connected.
final class TextSizeShotsTests: XCTestCase {
    static let sizes = [
        ("L", "UICTContentSizeCategoryL"),
        ("AX3", "UICTContentSizeCategoryAccessibilityXL"),
        ("AX5", "UICTContentSizeCategoryAccessibilityXXXL"),
    ]

    override func setUpWithError() throws {
        continueAfterFailure = true
        addUIInterruptionMonitor(withDescription: "notifications") { alert in
            for b in ["Allow", "OK", "Don’t Allow"] where alert.buttons[b].exists { alert.buttons[b].tap(); return true }
            return false
        }
    }

    func launch(size: String, appearance: String) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment["OP_APP_DEV_LINK"] = ProcessInfo.processInfo.environment["OP_APP_DEV_LINK"] ?? ""
        // The system's text size for this run, and the app's own Appearance setting (UserDefaults "appearance").
        app.launchArguments += ["-UIPreferredContentSizeCategoryName", size, "-appearance", appearance]
        app.launch()
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.01)).tap() // clear of the content; a centre tap can land on a large-text button
        sleep(3)
        return app
    }

    func shot(_ app: XCUIApplication, _ name: String) {
        sleep(1)
        let a = XCTAttachment(screenshot: app.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    func testTextSizesLightAndDark() throws {
        let phone = UIDevice.current.userInterfaceIdiom == .phone
        let d = phone ? "iphone" : "ipad"
        XCUIDevice.shared.orientation = .portrait
        for (label, size) in Self.sizes {
            for appearance in ["Light", "Dark"] {
                let app = launch(size: size, appearance: appearance)
                let tag = "\(d)-\(label)-\(appearance.lowercased())"
                shot(app, "\(tag)-1-launch")
                let gear = app.buttons["toolbar.settings"].firstMatch
                if gear.waitForExistence(timeout: 3) {
                    gear.tap()
                    shot(app, "\(tag)-4-settings")
                    app.swipeUp()
                    shot(app, "\(tag)-5-settings-scrolled")
                } else if app.staticTexts["No page to load from"].exists {
                    let connect = app.buttons["empty.connect"]
                    XCTAssertTrue(connect.isHittable, "the no-page screen offers Connect to a Node")
                    connect.tap()
                    XCTAssertTrue(app.navigationBars["Settings"].waitForExistence(timeout: 5), "Connect to a Node opens Settings")
                    shot(app, "\(tag)-4-settings")
                }
                app.terminate()
            }
        }
    }

    /// Xcode's audit (dynamic type, clipped text, contrast, labels, hit areas) on the main screens at AX5.
    func testAccessibilityAuditAtLargestSize() throws {
        let app = launch(size: "UICTContentSizeCategoryAccessibilityXXXL", appearance: "Dark")
        var found: [String] = []
        func audit(_ screen: String) {
            do {
                try app.performAccessibilityAudit { issue in
                    found.append("\(screen): \(issue.auditType) \(issue.compactDescription) [\(issue.element?.debugDescription.prefix(160) ?? "-")]")
                    return true // record, do not fail: the list is the deliverable
                }
            } catch {
                found.append("\(screen): audit failed: \(error)")
            }
        }
        audit("launch")
        if app.buttons["toolbar.settings"].firstMatch.waitForExistence(timeout: 5) {
            app.buttons["toolbar.settings"].firstMatch.tap()
            audit("settings")
        }
        let note = XCTAttachment(string: found.isEmpty ? "no issues" : found.joined(separator: "\n"))
        note.name = "accessibility-audit-AX5-dark"
        note.lifetime = .keepAlways
        add(note)
    }
}
