import XCTest

final class ShellToggleUITests: ShellUITestCase {
    /// More › Switch to Web UI or one tap on Switch to Native UI, then Settings › Appearance › Use new native UI, swap the page shell
    /// and the native shell, both ways, with no relaunch; the Settings switch shows the shell on screen.
    func testToggleSwitchesShells() throws {
        let app = launch(native: false)
        let pulse = app.buttons["Pulse"].firstMatch, connect = app.buttons["empty.connect"].firstMatch
        let shown = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in pulse.exists || connect.exists }, object: nil)
        XCTAssertEqual(XCTWaiter().wait(for: [shown], timeout: 20), .completed, "a shell shows")
        let startedNative = pulse.exists
        for native in [!startedNative, startedNative] {
            if pulse.exists {
                XCTAssertFalse(app.buttons["rail.switchToWeb"].exists, "Switch to Web UI is not on the rail")
                app.buttons["More"].firstMatch.tap()
            }
            (pulse.exists ? app.buttons["rail.switchToWeb"] : app.buttons["web.switchToNative"]).firstMatch.tap()
            XCTAssertTrue((native ? pulse : connect).waitForExistence(timeout: 10), native ? "quick switch: native shell" : "quick switch: page shell")
            XCTAssertFalse((native ? connect : pulse).exists)
            shot(app, native ? "toggle-quick-glass" : "toggle-quick-classic")
        }
        for native in [!startedNative, startedNative] {
            flip(app)
            XCTAssertTrue((native ? pulse : connect).waitForExistence(timeout: 10), native ? "native shell" : "page shell")
            XCTAssertFalse((native ? connect : pulse).exists)
            shot(app, native ? "toggle-glass" : "toggle-classic")
        }
    }
    /// A swatch in Settings › Appearance is chosen at a tap and still chosen after a relaunch.
    func testBackdropChoicePersists() throws {
        // the demo mesh's question raises a notification banner: swipe it off the screen
        addUIInterruptionMonitor(withDescription: "banner") { banner in
            guard banner.elementType != .alert else { return false }
            if banner.exists { banner.swipeUp() }
            return banner.waitForNonExistence(timeout: 10) }
        let app = launch(native: true)
        func swatch(_ id: String) -> XCUIElement { app.buttons["settings.backdrop.\(id)"].firstMatch }
        func openSettings() {
            XCTAssertTrue(app.buttons["More"].firstMatch.waitForExistence(timeout: 20), "the native shell")
            app.buttons["More"].firstMatch.tap(); app.buttons["Settings"].firstMatch.tap()
            XCTAssertTrue(app.navigationBars["Settings"].waitForExistence(timeout: 10), "Settings opens")
            for _ in 0..<8 where !(swatch("ridge").exists && swatch("ridge").isHittable) { app.swipeUp() }
        }
        openSettings()
        swatch("ridge").tap()
        XCTAssertTrue(swatch("ridge").isSelected && !swatch("mesh").isSelected, "Ridge is chosen")
        shot(app, "backdrop-picker")
        app.terminate()
        app.launch()
        openSettings()
        XCTAssertTrue(swatch("ridge").isSelected, "Ridge is still chosen after a relaunch")
        swatch("mesh").tap() // the default again for the tests that follow
    }
    private func flip(_ app: XCUIApplication) {
        let native = app.buttons["Pulse"].exists
        if native { app.buttons["More"].firstMatch.tap(); app.buttons["Settings"].firstMatch.tap() }
        else { app.buttons["empty.connect"].firstMatch.tap() }
        XCTAssertTrue(app.navigationBars["Settings"].waitForExistence(timeout: 10), "Settings opens")
        let toggle = app.switches["Use new native UI"].firstMatch
        for _ in 0..<8 where !(toggle.exists && toggle.isHittable) { app.swipeUp() }
        XCTAssertEqual(toggle.value as? String, native ? "1" : "0", "the Settings switch shows the shell on screen")
        toggle.coordinate(withNormalizedOffset: CGVector(dx: 0.86, dy: 0.5)).tap() // the switch, in the row's trailing edge; the label does not flip it
        closeSettings(app)
    }
    /// Done on the Settings bar; where the tree offers none (iPhone Duo), a tap beside the form sheet, then drags down from the bar.
    private func closeSettings(_ app: XCUIApplication) {
        let bar = app.navigationBars["Settings"]
        let done = app.buttons.matching(NSPredicate(format: "label IN {'Done', 'checkmark'} OR identifier IN {'Done', 'checkmark'}"))
            .allElementsBoundByIndex.first { $0.isHittable && $0.frame.midY >= bar.frame.minY && $0.frame.midY <= bar.frame.maxY }
        done?.tap()
        if bar.waitForNonExistence(timeout: 3) { return }
        let window = app.windows.firstMatch.frame, origin = app.coordinate(withNormalizedOffset: .zero)
        if bar.frame.minX > 20 { origin.withOffset(CGVector(dx: bar.frame.minX / 2, dy: window.midY)).tap(); if bar.waitForNonExistence(timeout: 3) { return } }
        for _ in 0..<3 where bar.exists {
            bar.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).press(forDuration: 0.1, thenDragTo: origin.withOffset(CGVector(dx: bar.frame.midX, dy: window.maxY - 4)))
            if bar.waitForNonExistence(timeout: 3) { return }
        }
        XCTFail("Settings closes")
    }
}
