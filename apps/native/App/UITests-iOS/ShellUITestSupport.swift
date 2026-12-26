import XCTest

/// The native shell on the demo mesh (OP_APP_DEMO, a debug build; no node): the shared setup and helpers of the shell UI tests,
/// which check the Settings switch, the rail, back controls, Quotas, the transcript and the Reply pill clear of each other, with screenshots for review.
class ShellUITestCase: XCTestCase {
    override func setUpWithError() throws {
        continueAfterFailure = true
        addUIInterruptionMonitor(withDescription: "notifications") { alert in
            for b in ["Allow", "OK", "Don’t Allow"] where alert.buttons[b].exists { alert.buttons[b].tap(); return true }
            return false }
        XCUIDevice.shared.orientation = .portrait
    }
    override func tearDownWithError() throws { XCUIDevice.shared.orientation = .portrait }
    /// `native` pins the shell for this launch only (the argument domain); without it the saved switch decides.
    func launch(native: Bool) -> XCUIApplication {
        let app = XCUIApplication(); app.launchEnvironment["OP_APP_DEMO"] = "1"
        if native { app.launchArguments += ["-native.shell", "YES"] }
        app.launch()
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.01)).tap() // lets the interruption monitor answer the permission prompt
        return app
    }
    func shot(_ app: XCUIApplication, _ name: String) {
        let a = XCTAttachment(screenshot: app.screenshot()); a.lifetime = .keepAlways
        a.name = "shell-\(name)-\(XCUIDevice.shared.orientation.isLandscape ? "landscape" : "portrait")"; add(a)
    }
    func label(_ text: String) -> NSPredicate { NSPredicate(format: "label BEGINSWITH %@", text) }
    private var flagFrames: [Bool: CGRect] = [:]
    /// One report flag on every screen: a full tap target inside the window, in one place per orientation.
    private func checkFlag(_ app: XCUIApplication) {
        let flags = app.buttons.matching(NSPredicate(format: "label == 'Report a problem'")), landscape = XCUIDevice.shared.orientation.isLandscape
        guard flags.count == 1 else { return XCTFail("\(flags.count) report flags") }
        let f = flags.firstMatch.frame, seen = flagFrames[landscape] ?? f
        flagFrames[landscape] = seen
        XCTAssertTrue(min(f.width, f.height) >= 43.5 && app.windows.firstMatch.frame.contains(f), "flag \(f) takes a 44 pt tap inside the window")
        XCTAssertTrue(abs(f.minX - seen.minX) <= 0.5 && abs(f.minY - seen.minY) <= 0.5, "flag \(f) moved from \(seen)")
    }
    /// The report flag, the rail's buttons, every back control and the Quotas button, each once.
    func chrome(_ app: XCUIApplication) -> [(String, CGRect)] {
        checkFlag(app)
        var out = ["Report a problem", "Pulse", "Topics", "Review", "Nodes", "Voice", "More", "Quotas"].map { ($0, app.buttons[$0].firstMatch) }
            .filter { $0.1.exists }.map { ($0.0, $0.1.frame) }
        for b in (app.buttons.matching(NSPredicate(format: "label == 'Back'")).allElementsBoundByIndex + app.navigationBars.buttons.allElementsBoundByIndex) where b.exists && !out.contains(where: { $0.1 == b.frame }) { out.append(("back", b.frame)) }
        return out
    }
    func assertApart(_ frames: [(String, CGRect)], _ screen: String) {
        for i in frames.indices { for j in frames.indices where j > i {
            let both = frames[i].1.intersection(frames[j].1)
            XCTAssertFalse(!both.isNull && both.width > 0.5 && both.height > 0.5, "\(screen): \(frames[i]) overlaps \(frames[j])")
        } }
    }
    var isDuo: Bool {
        ProcessInfo.processInfo.environment["SIMULATOR_DEVICE_NAME"]?.contains("Duo") == true || UIDevice.current.name.contains("Duo")
    }
    /// Where `resizes`, the window must change size; iPhone Duo's simulator keeps its (466, 678) window, so only the orientation is checked.
    func turn(_ app: XCUIApplication, _ o: UIDeviceOrientation, resizes: Bool) {
        let window = app.windows.firstMatch, before = window.frame.size
        XCUIDevice.shared.orientation = o
        XCTAssertEqual(XCUIDevice.shared.orientation, o, "device turned to \(o.rawValue)")
        guard resizes else { return }
        let turned = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in window.frame.size != before }, object: nil)
        XCTAssertEqual(XCTWaiter().wait(for: [turned], timeout: 10), .completed, "window resized on turn to \(o.rawValue)")
    }
    /// The Reply pill; glass makes it a pop-up button rather than a button to XCUITest.
    func replyPill(_ app: XCUIApplication) -> XCUIElement { app.descendants(matching: .any).matching(NSPredicate(format: "label == 'Reply' AND elementType IN %@", [XCUIElement.ElementType.button.rawValue, XCUIElement.ElementType.popUpButton.rawValue])).firstMatch }
    /// Taps Reply, types `text` into the composer and sends it; the text lands in the thread and the composer closes.
    func replyAndSend(_ app: XCUIApplication, _ text: String, _ what: String) {
        let field = app.descendants(matching: .any).matching(NSPredicate(format: "identifier == 'reply.text' AND (elementType == %lu OR elementType == %lu)",
            XCUIElement.ElementType.textView.rawValue, XCUIElement.ElementType.textField.rawValue)).firstMatch
        XCTAssertTrue(replyPill(app).waitForExistence(timeout: 10), "\(what): Reply pill")
        replyPill(app).tap()
        XCTAssertTrue(field.waitForExistence(timeout: 10), "\(what): Reply opens the composer")
        field.tap(); field.typeText(text)
        app.buttons["Send"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts.matching(label(text)).firstMatch.waitForExistence(timeout: 10), "\(what): the reply shows in the thread")
        XCTAssertTrue(field.waitForNonExistence(timeout: 10), "\(what): the composer closes after Send")
    }
    func card(_ app: XCUIApplication, _ id: String) -> XCUIElement { app.buttons["pulse.post.\(id)"].firstMatch }
    func toPulse(_ app: XCUIApplication) { app.buttons["Pulse"].firstMatch.tap(); XCTAssertTrue(app.buttons["Activity"].firstMatch.waitForExistence(timeout: 10), "Pulse") }
    /// What springboard's status bar draws: its labelled parts (the bar's own frame is the whole overlay).
    func statusItems() -> [(String, CGRect)] {
        let bars = XCUIApplication(bundleIdentifier: "com.apple.springboard").statusBars.allElementsBoundByIndex
        let items = bars.flatMap { bar in bar.descendants(matching: .any).matching(NSPredicate(format: "label != ''")).allElementsBoundByIndex.map { ($0.label, $0.frame) }.filter { !$0.1.isEmpty && $0.1 != bar.frame } }
        XCTAssertFalse(items.isEmpty, "the status bars \(bars.map(\.frame)) show their items")
        // iPhone Duo on iOS 27.3 lists a second, empty bar and draws its battery as a ring around wifi and cellular: keep the outer items
        return items.filter { i in !items.contains { $0.1 != i.1 && $0.1.contains(i.1) } }
    }
}
