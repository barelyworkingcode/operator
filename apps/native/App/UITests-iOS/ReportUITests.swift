import XCTest

final class ReportUITests: ShellUITestCase {
    /// A shake over the New post sheet opens the report with a picture,
    /// Send closes it back to New post, and the note and the app's build are in the Chief thread.
    func testReportByShake() throws {
        let app = launch(native: true), note = "The list is empty"
        XCTAssertTrue(card(app, "1a2b3c4d-5e6f70").waitForExistence(timeout: 20), "the demo mesh's Login form post card")
        app.buttons["New post"].firstMatch.tap()
        let compose = app.descendants(matching: .any)["compose.text"].firstMatch, field = app.descendants(matching: .any)["report.note"].firstMatch
        XCTAssertTrue(compose.waitForExistence(timeout: 10), "New post opens")
        // the notification behind the simulator's Device > Shake
        CFNotificationCenterPostNotification(CFNotificationCenterGetDarwinNotifyCenter(), CFNotificationName("com.apple.UIKit.SimulatorShake" as CFString), nil, nil, true)
        XCTAssertTrue(field.waitForExistence(timeout: 10), "a shake opens the report over New post")
        XCTAssertTrue(app.descendants(matching: .any)["report.picture"].firstMatch.waitForExistence(timeout: 10), "the report has a picture")
        field.tap(); field.typeText(note)
        shot(app, "report")
        app.buttons["Send"].firstMatch.tap()
        XCTAssertTrue(field.waitForNonExistence(timeout: 10), "the report closes after Send")
        XCTAssertTrue(compose.waitForExistence(timeout: 10), "New post is still open")
        app.buttons["Cancel"].firstMatch.tap()
        XCTAssertTrue(compose.waitForNonExistence(timeout: 10), "New post closes")
        app.buttons["Chief"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts.matching(label("Report: \(note)")).firstMatch.waitForExistence(timeout: 10), "the note is in the Chief thread")
        let build = NSPredicate(format: "label MATCHES %@", #"(?s).*\napp: ios \S+ \S+ \(\d+\)\n.*"#)
        XCTAssertTrue(app.staticTexts.matching(build).firstMatch.exists, "the report names the version, commit and build number")
        shot(app, "report-context")
    }
}
