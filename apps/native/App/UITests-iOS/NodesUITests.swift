import XCTest

final class NodesUITests: ShellUITestCase {
    /// The Topics side on the demo mesh: the topic that needs the owner with its lead first, quiet topics and sessions in no
    /// topic collapsed, and rows that open a Thread or a terminal.
    func testTopicsSide() throws {
        let app = launch(native: true), tab = app.buttons["rail.nodes"].firstMatch
        XCTAssertTrue(tab.waitForExistence(timeout: 20), "the rail's Nodes")
        XCTAssertFalse(app.buttons["Topics"].exists, "no Topics button on the rail")
        tab.tap()
        let any = app.descendants(matching: .any)
        func header(_ id: String) -> XCUIElement { any["topics.topic.\(id)"].firstMatch }
        func row(_ ref: String) -> XCUIElement { app.buttons["topics.session.\(ref)"].firstMatch }
        let login = header("1a2b3c4d-5e6f70"), notes = header("00000000-0000b2"), briefing = header("00000000-0000b1")
        XCTAssertTrue(login.waitForExistence(timeout: 10), "Topics shows first")
        XCTAssertTrue(app.segmentedControls.buttons["Topics"].firstMatch.isSelected, "the switch is on Topics")
        XCTAssertTrue(row("op-box1-w3/w2").waitForExistence(timeout: 10), "every node's sessions")
        XCTAssertTrue(login.label.contains("Login form") && login.label.contains("4 agents"), login.label)
        let lead = row("local/pm-login"), w1 = row("op-box1/w1")
        XCTAssertTrue(lead.label.contains("Lead") && lead.label.contains("Needs you"), lead.label)
        for r in ["op-box1/w1", "op-box1-w3/w2", "op-box1/dev"] { XCTAssertLessThan(lead.frame.minY, row(r).frame.minY, "the lead is above \(r)") }
        for part in ["w1", "Working · op-box1 · claude-sonnet-5-5", "go test"] { XCTAssertTrue(w1.label.contains(part), "\(part) in \(w1.label)") }
        let quiet = any["topics.quiet"].firstMatch, loose = any["topics.notopic"].firstMatch
        XCTAssertTrue(notes.label.contains("AB#7") && notes.label.contains("1 agent"), notes.label)
        let order = [app.staticTexts["Needs you"].firstMatch, login, app.staticTexts["Working"].firstMatch, notes, quiet, loose].map(\.frame.minY)
        XCTAssertEqual(order, order.sorted(), "Needs you, Working, Quiet, No topic, each above its topics")
        XCTAssertEqual([quiet.label, loose.label], ["Quiet 1", "No topic 2"])
        XCTAssertFalse(briefing.exists || row("op-box1/shell-1").exists, "both start collapsed")
        shot(app, "topics")
        w1.tap()
        XCTAssertTrue(app.staticTexts.matching(label("The check rejects")).firstMatch.waitForExistence(timeout: 10), "w1's Thread")
        app.buttons["Back"].firstMatch.tap()
        XCTAssertTrue(quiet.waitForExistence(timeout: 10), "Back returns to Topics")
        for _ in 0..<4 where !quiet.isHittable { app.swipeUp() }
        quiet.tap()
        XCTAssertTrue(briefing.waitForExistence(timeout: 10), "Quiet opens")
        XCTAssertTrue(briefing.label.contains("0 agents"), briefing.label)
        XCTAssertFalse(app.staticTexts["Ship 0.41.0"].exists, "a done topic is not listed")
        for _ in 0..<4 where !loose.isHittable { app.swipeUp() }
        loose.tap()
        XCTAssertTrue(row("local/chief").waitForExistence(timeout: 10), "No topic opens")
        XCTAssertFalse(row("local/old-1").exists, "an ended session is not listed")
        for _ in 0..<4 where !row("op-box1/shell-1").isHittable { app.swipeUp() }
        shot(app, "topics-open")
        row("op-box1/shell-1").tap()
        XCTAssertTrue(app.staticTexts["Live"].firstMatch.waitForExistence(timeout: 10), "shell-1's terminal, live")
    }

    /// Nodes on the demo mesh: every node in order with its state, live sessions as plain text, a chat session drops into
    /// its Thread under one Back, and the rail's Nodes returns to the list; a terminal session drops into its terminal; then the Goals side.
    func testNodesDropIn() throws {
        let app = launch(native: true)
        let tab = app.buttons["rail.nodes"].firstMatch
        XCTAssertTrue(tab.waitForExistence(timeout: 20), "the rail's Nodes")
        tab.tap()
        XCTAssertTrue(tab.isSelected, "Nodes is the selected tab")
        app.segmentedControls.buttons["Nodes"].firstMatch.tap()
        XCTAssertTrue(app.scrollViews.firstMatch.staticTexts["Nodes"].firstMatch.waitForExistence(timeout: 10), "the Nodes heading")
        let names = ["local", "op-box1", "op-box1-w3", "op-win"]
        let rows = names.map { app.descendants(matching: .any)["node.\($0)"].firstMatch }
        for (name, row) in zip(names, rows) { XCTAssertTrue(row.waitForExistence(timeout: 10), "node \(name)") }
        XCTAssertEqual(rows.map(\.frame.minY), rows.map(\.frame.minY).sorted(), "nodes in order")
        XCTAssertGreaterThan(rows[2].frame.minX, rows[1].frame.minX, "op-box1-w3 indented under op-box1")
        XCTAssertTrue(rows[3].label.contains("offline") && rows[3].label.contains("0 live"), "op-win: \(rows[3].label)")
        XCTAssertTrue(rows[1].label.contains(", node, online") && rows[1].label.contains("3 live"), "op-box1: \(rows[1].label)")
        let sessions = app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH 'nodes.session.'"))
        XCTAssertTrue(app.buttons["nodes.session.op-box1-w3/w2"].firstMatch.label.contains("Screenshot the sign-in page"), "w2 under op-box1-w3")
        XCTAssertFalse(app.buttons["nodes.session.local/old-1"].exists, "an exited session is not listed")
        for s in sessions.allElementsBoundByIndex { XCTAssertFalse(s.label.contains("`") || s.label.contains("**"), "plain text: \(s.label)") }
        shot(app, "nodes")

        let w1 = app.buttons["nodes.session.op-box1/w1"].firstMatch
        w1.tap()
        XCTAssertTrue(replyPill(app).waitForExistence(timeout: 10), "w1's Thread")
        XCTAssertTrue(app.staticTexts.matching(label("The check rejects")).firstMatch.waitForExistence(timeout: 10), "w1's transcript")
        XCTAssertEqual(app.buttons.matching(NSPredicate(format: "label == 'Back'")).count, 1, "one Back")
        XCTAssertEqual(app.navigationBars.buttons.count, 0, "no navigation-bar button")
        shot(app, "nodes-thread")
        app.buttons["Back"].firstMatch.tap()
        XCTAssertTrue(rows[0].waitForExistence(timeout: 10), "Back returns to Nodes")
        w1.tap()
        XCTAssertTrue(replyPill(app).waitForExistence(timeout: 10), "w1's Thread again")
        tab.tap()
        XCTAssertTrue(rows[0].waitForExistence(timeout: 10), "Nodes pops to its list")
        XCTAssertFalse(app.buttons["Back"].exists, "no Back on the list")
        app.buttons["nodes.session.op-box1/shell-1"].firstMatch.tap()
        // SwiftTerm draws the screen without accessibility text; the pane's status bar shows the stream is live
        XCTAssertTrue(app.staticTexts["Live"].firstMatch.waitForExistence(timeout: 10), "shell-1's terminal, live")
        XCTAssertTrue(app.buttons["Keyboard"].firstMatch.exists, "the terminal's keyboard control")
        for b in ["Keyboard", "Release"] { XCTAssertGreaterThanOrEqual(app.buttons[b].firstMatch.frame.height, 44, "\(b) touch target") }
        shot(app, "nodes-terminal")
        app.buttons["Back"].firstMatch.tap()
        XCTAssertTrue(rows[0].waitForExistence(timeout: 10), "Back returns to Nodes from the terminal")

        app.segmentedControls.buttons["Goals"].firstMatch.tap()
        let goals = ["g-1", "g-2"].map { app.descendants(matching: .any)["goals.goal.\($0)"].firstMatch }
        XCTAssertTrue(goals[0].waitForExistence(timeout: 10), "the chief's goals")
        for (goal, parts) in zip(goals, [["Ship the native app preview", "g-1 · 2d"], ["before the release goes out", "g-2 · 3h"]]) {
            for part in parts { XCTAssertTrue(goal.label.contains(part), "\(part) in \(goal.label)") }
        }
        XCTAssertLessThan(goals[0].frame.minY, goals[1].frame.minY, "oldest first")
        shot(app, "goals")
    }
}
