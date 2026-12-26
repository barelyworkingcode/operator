import XCTest

/// The native shell against a seeded scratch node (`test-ios-sim.sh --e2e`); OP_E2E_LINK comes from the runner.
final class LiveE2EUITests: XCTestCase {
    var app: XCUIApplication!

    override func setUpWithError() throws {
        continueAfterFailure = false
        let link = ProcessInfo.processInfo.environment["OP_E2E_LINK"] ?? ""
        try XCTSkipIf(link.isEmpty, "needs OP_E2E_LINK: test-ios-sim.sh --e2e")
        addUIInterruptionMonitor(withDescription: "notifications") { alert in
            for b in ["Allow", "OK", "Don’t Allow"] where alert.buttons[b].exists { alert.buttons[b].firstMatch.tap(); return true }
            return false
        }
        XCUIDevice.shared.orientation = .portrait
        app = XCUIApplication()
        app.launchEnvironment["OP_APP_DEV_LINK"] = link
        app.launch()
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.01)).tap() // lets the interruption monitor answer the permission prompt
        let toNative = app.buttons["web.switchToNative"].firstMatch
        if toNative.waitForExistence(timeout: 5) { toNative.tap() }
    }

    private func any(_ id: String) -> XCUIElement { app.descendants(matching: .any)[id].firstMatch }
    private func text(_ s: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", s)).firstMatch
    }
    private func card(_ s: String) -> XCUIElement {
        app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH 'pulse.post.' AND label CONTAINS %@", s)).firstMatch
    }
    private func shows(_ e: XCUIElement, _ what: String, _ timeout: TimeInterval = 10) {
        XCTAssertTrue(e.waitForExistence(timeout: timeout), what)
    }
    private func tap(_ label: String) {
        let b = app.buttons[label].firstMatch
        shows(b, label)
        b.tap()
    }
    /// Types into the text view `id`, then taps its Send.
    private func send(_ id: String, _ words: String) {
        let box = app.textViews[id].firstMatch
        shows(box, id)
        box.tap()
        box.typeText(words)
        let go = app.buttons["Send"].firstMatch
        shows(go, "Send")
        let ready = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in go.isEnabled }, object: nil)
        XCTAssertEqual(XCTWaiter().wait(for: [ready], timeout: 10), .completed, "Send ready")
        go.tap()
    }
    private func reply(_ words: String) {
        tap("Reply")
        send("reply.text", words)
        shows(text("echo: \(words)"), "echo: \(words)", 30)
    }

    /// Every rail tab shows live data, and the page and native shells swap both ways.
    func testRailTabsAndShellSwitch() throws {
        shows(card("E2E sign-in copy"), "seeded card", 20)
        tap("Activity")
        shows(app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH 'activity.'")).firstMatch, "activity row")
        tap("Pulse")
        tap("Review")
        shows(app.staticTexts["Review"].firstMatch, "Review")
        tap("Nodes")
        shows(any("topics.quiet"), "the lead-less briefing's Quiet group")
        any("topics.quiet").tap() // the seeded topic is in it while its lead is idle
        shows(app.descendants(matching: .any).matching(NSPredicate(format: "identifier BEGINSWITH 'topics.topic.' AND label CONTAINS 'E2E sign-in copy'")).firstMatch, "seeded topic")
        app.segmentedControls.buttons["Nodes"].firstMatch.tap()
        shows(any("node.local"), "Nodes")
        tap("Voice")
        tap("End")
        tap("Pulse")
        tap("More")
        let toWeb = any("rail.switchToWeb")
        shows(toWeb, "rail.switchToWeb")
        toWeb.tap()
        // the web view is the page shell; where the host draws a rail (iPhone Duo) the page hides its own mode tabs, so no page label is a safe marker
        shows(app.webViews.firstMatch, "page shell", 30)
        tap("web.switchToNative")
        shows(app.staticTexts["Pulse"].firstMatch, "native shell again")
        tap("More")
        tap("Settings")
        shows(app.navigationBars["Settings"], "Settings bar")
    }

    /// New post, replies to the lead and to a worker, the work and inspector views, and quoting, all against live updates.
    func testJourneys() throws {
        shows(card("E2E sign-in copy"), "seeded card", 20)
        tap("New post")
        send("compose.text", "E2E new post")
        XCTAssertTrue(app.textViews["compose.text"].firstMatch.waitForNonExistence(timeout: 10), "compose closes")
        tap("Pulse")
        shows(card("E2E new post"), "new post card")
        shows(card("echo: E2E new post"), "lead echo on the card", 30)

        card("E2E sign-in copy").tap()
        reply("e2e reply")

        // the inspector first: expanding the work pushes the badge far off screen
        let part = app.descendants(matching: .any).matching(identifier: "thread.part")
            .containing(.button, identifier: "part.more").firstMatch
        shows(part, "worker part")
        part.buttons["part.badge"].tap()
        shows(any("inspector.tool"), "inspector tool row")
        let earlier = any("inspector.loadEarlier")
        for _ in 0..<40 where !(earlier.exists && earlier.isHittable) { app.scrollViews.firstMatch.swipeDown(velocity: .fast) } // opens at the bottom
        shows(earlier, "Load earlier")
        earlier.tap()
        XCTAssertTrue(earlier.waitForNonExistence(timeout: 30), "Load earlier goes away")
        tap("Back")

        let more = any("part.more")
        shows(more, "worker work button")
        more.tap()
        shows(any("part.work"), "part.work")

        reply("@w1 ping e2e")

        for (menu, name) in [("post.quote", "Quote check"), ("post.quoteall", "Quote check")] {
            tap("Pulse")
            shows(card("E2E briefing"), "briefing card")
            card("E2E briefing").tap()
            let line = app.staticTexts["Sign-in copy: one decision waits on you."].firstMatch
            shows(line, "post paragraph")
            line.press(forDuration: 1)
            let item = app.buttons[menu].firstMatch
            shows(item, menu)
            item.tap()
            send("compose.text", name)
            shows(any("thread.quote"), "thread.quote after \(menu)", 30)
        }
    }
}
