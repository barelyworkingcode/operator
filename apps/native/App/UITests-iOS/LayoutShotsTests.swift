import XCTest

/// Drives the iOS app against a dev node and attaches screenshots for a layout review (DESIGN §3).
/// OP_APP_DEV_LINK comes from the runner: `TEST_RUNNER_OP_APP_DEV_LINK=... xcodebuild test`.
final class LayoutShotsTests: XCTestCase {
    var app: XCUIApplication!

    override func setUpWithError() throws {
        continueAfterFailure = true
        addUIInterruptionMonitor(withDescription: "notifications") { alert in
            for b in ["Allow", "OK", "Don’t Allow"] where alert.buttons[b].exists { alert.buttons[b].tap(); return true }
            return false
        }
        app = XCUIApplication()
        app.launchEnvironment["OP_APP_DEV_LINK"] = ProcessInfo.processInfo.environment["OP_APP_DEV_LINK"] ?? ""
        app.launch()
        app.tap() // lets the interruption monitor answer the permission prompt
        sleep(4)
        app.tap()
    }

    func shot(_ name: String) {
        sleep(1)
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    /// The app opens straight into the chief's page, with the native Settings button.
    func testWebWorkspace() throws {
        try XCTSkipIf((ProcessInfo.processInfo.environment["OP_APP_DEV_LINK"] ?? "").isEmpty, "needs a dev node")
        XCUIDevice.shared.orientation = .portrait
        XCTAssertTrue(app.webViews.firstMatch.waitForExistence(timeout: 20))
        // the web view exists before its page loads; the page's Workspace mode tab (not exposed as a button) means it loaded and signed in
        XCTAssertTrue(app.webViews.descendants(matching: .any)["Workspace"].firstMatch.waitForExistence(timeout: 30), "page loaded")
        shot("web-portrait")
        XCTAssertFalse(app.navigationBars["Operator"].exists)
        XCTAssertTrue(app.buttons["toolbar.settings"].firstMatch.isHittable)
        if UIDevice.current.userInterfaceIdiom == .phone { landscapeRail() }
        XCTAssertFalse(app.buttons["tab.inbox"].firstMatch.exists)
    }

    /// iPhone landscape in a session: Attach and Send sit at the trailing edge, with no Settings, the composer stays above the keyboard, and Send sends.
    /// Attach opening the photo chooser is checked by hand on the simulator.
    private func landscapeRail() {
        // Open chat1 through the app's link door while in portrait: a phone zooms to that one pane, and the zoom outlasts the
        // rotation, so landscape shows chat1 and its composer whatever panes the page had open. A page session id is
        // <host>/<name>, and devnode.sh names its host local. XCUIApplication.open would relaunch the app; the system
        // hands the link to the running one.
        XCUIDevice.shared.system.open(URL(string: "opapp://s/local/chat1")!)
        let confirm = XCUIApplication(bundleIdentifier: "com.apple.springboard").buttons["Open"] // iOS may ask before opening a link
        if confirm.waitForExistence(timeout: 3) { confirm.tap() }
        let box = app.webViews.textViews.firstMatch
        if !box.waitForExistence(timeout: 20) {
            let tree = XCTAttachment(string: app.webViews.firstMatch.debugDescription)
            tree.name = "web-tree"; tree.lifetime = .keepAlways; add(tree)
            XCTFail("no composer after opening local/chat1")
        }
        XCUIDevice.shared.orientation = .landscapeLeft
        let window = app.windows.firstMatch
        let turned = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in window.frame.width > window.frame.height }, object: nil)
        XCTAssertEqual(XCTWaiter().wait(for: [turned], timeout: 10), .completed)
        let width = window.frame.maxX
        for id in ["rail.attach", "rail.send"] {
            let b = app.buttons[id].firstMatch
            XCTAssertTrue(b.waitForExistence(timeout: 10), id)
            XCTAssertTrue(b.isHittable, id)
            XCTAssertGreaterThan(b.frame.midX, width - 64, id)
        }
        XCTAssertFalse(app.buttons["toolbar.settings"].firstMatch.exists)
        shot("web-landscape")
        XCTAssertTrue(box.waitForExistence(timeout: 10))
        box.tap()
        let keyboard = app.keyboards.firstMatch
        XCTAssertTrue(keyboard.waitForExistence(timeout: 10))
        XCTAssertLessThanOrEqual(box.frame.maxY, keyboard.frame.minY)
        box.typeText("rail-send")
        XCTAssertLessThanOrEqual(keyboard.frame.minY - app.buttons["rail.attach"].firstMatch.frame.maxY, 24) // at the bottom, not centred
        shot("web-keyboard")
        app.buttons["rail.send"].firstMatch.tap()
        let sent = XCTNSPredicateExpectation(predicate: NSPredicate(format: "NOT (value CONTAINS 'rail-send')"), object: box)
        XCTAssertEqual(XCTWaiter().wait(for: [sent], timeout: 10), .completed)
        XCUIDevice.shared.orientation = .portrait
    }
}
