import XCTest

final class PulseUITests: ShellUITestCase {
    /// A lead's thread opens on its workers' lines, each opening its report; Regenerate remakes them, Full thread and a reply show the transcript;
    /// Reply on a lead with a pending question and on one without; the Inspector and Back; a lead-less post's Reply wakes its lead;
    /// the compose sheet creates a post whose card opens; Activity rows open their post;
    /// the filter chips list Active, Unread, Done and All; a swipe marks a card Done on the node and Reopens it.
    func testReplyInspectComposeActivity() throws {
        let app = XCUIApplication(), login = app.buttons["pulse.post.1a2b3c4d-5e6f70"].firstMatch
        app.launchEnvironment = ["OP_APP_DEMO": "1", "OP_APP_DEMO_SUMMARY": "1"]
        app.launchArguments += ["-native.shell", "YES"]
        app.launch()
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.01)).tap() // lets the interruption monitor answer the permission prompt
        XCTAssertTrue(login.waitForExistence(timeout: 20), "the demo mesh's Login form post card")
        XCTAssertTrue((login.value as? String)?.contains("Unread") == true, "a post never opened is unread: \(String(describing: login.value))")
        let shipped = card(app, "00000000-0000b3")
        XCTAssertFalse(app.buttons["Archived"].exists, "the filter replaces Archived")
        XCTAssertFalse(shipped.exists, "Active hides the done post")
        XCTAssertTrue(app.buttons["Allow"].firstMatch.exists, "Active leads with Needs You")
        filter(app, "Unread", shot: "pulse-filter")
        XCTAssertTrue(login.waitForExistence(timeout: 10), "Unread lists the unopened Login form")
        XCTAssertFalse(shipped.exists, "a done post is never unread")
        filter(app, "Done")
        XCTAssertTrue(shipped.waitForExistence(timeout: 10), "Done lists a post closed 10 days ago")
        XCTAssertFalse(app.buttons["Allow"].firstMatch.exists, "Needs You shows only under Active")
        XCTAssertEqual(shipped.value as? String, "Done", "the done post shows Done and is not unread")
        XCTAssertFalse(login.exists, "Done hides the open post")
        filter(app, "All")
        XCTAssertTrue(shipped.waitForExistence(timeout: 10) && login.exists, "All lists open and done posts")
        filter(app, "Active")
        login.tap()
        let inspector = app.buttons["thread.inspector"].firstMatch
        summaryOfLoginForm(app, inspector)
        replyAndSend(app, "Land it on main", "Login form (pending question)")
        XCTAssertTrue(app.buttons["Full thread"].firstMatch.isSelected, "a reply switches to Full thread")
        inspector.tap()
        XCTAssertTrue(app.descendants(matching: .any)["inspector.tool"].firstMatch.waitForExistence(timeout: 10), "Inspector lists the tool entry")
        for kind in ["user", "result", "marker", "assistant"] { XCTAssertTrue(app.descendants(matching: .any)["inspector.\(kind)"].firstMatch.exists, "Inspector row \(kind)") }
        shot(app, "inspector")
        app.buttons["Back"].firstMatch.tap()
        XCTAssertTrue(inspector.waitForExistence(timeout: 10), "Back returns to the thread")
        toPulse(app)
        XCTAssertFalse((login.value as? String)?.contains("Unread") == true, "Back to Pulse leaves the opened post read")
        filter(app, "Unread")
        XCTAssertTrue(login.waitForNonExistence(timeout: 10), "Unread drops the opened post")
        filter(app, "Active")
        card(app, "00000000-0000b2").tap() // Release notes: a lead with no pending question
        let note = app.staticTexts["Summaries are not set up on this node."].firstMatch, dismiss = app.buttons["summary.dismiss"].firstMatch
        XCTAssertTrue(note.waitForExistence(timeout: 10) && dismiss.exists, "with no summarizer the thread says so, dismissibly")
        XCTAssertTrue(min(dismiss.frame.width, dismiss.frame.height) >= 43.5, "Dismiss \(dismiss.frame) takes a 44 pt tap")
        shot(app, "summary-note") // Dismiss is stored on the device, so it is not tapped
        replyAndSend(app, "Add the iOS notes", "Release notes (plain lead)")
        XCTAssertTrue(app.descendants(matching: .any)["thread.working"].firstMatch.waitForExistence(timeout: 10), "the busy lead shows Chief is working")
        toPulse(app)
        card(app, "00000000-0000b1").tap() // Morning briefing: a post with no lead
        XCTAssertTrue(app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'Login form: one decision waits on you'")).firstMatch.waitForExistence(timeout: 10), "the post text")
        let details = app.descendants(matching: .any)["markdown.details"].firstMatch
        let logText = app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'all green'")).firstMatch
        XCTAssertTrue(details.waitForExistence(timeout: 10), "the briefing's details block shows as a disclosure")
        XCTAssertFalse(logText.exists, "the disclosure starts collapsed")
        app.buttons.matching(NSPredicate(format: "label CONTAINS 'Build log'")).firstMatch.tap()
        XCTAssertTrue(logText.waitForExistence(timeout: 10), "a tap on Build log shows its text")
        shot(app, "post")
        quoteFromBriefing(app, "post.quoteall", "Morning briefing (whole post)")
        quoteFromBriefing(app, "post.quote", "Morning briefing (paragraph)")
        toPulse(app); card(app, "00000000-0000b1").tap()
        replyAndSend(app, "hi", "Morning briefing (lead-less post)")
        XCTAssertTrue(inspector.waitForExistence(timeout: 10), "the reply opens the woken lead's thread")
        shot(app, "woken-lead")
        toPulse(app)
        app.buttons["New post"].firstMatch.tap()
        let compose = app.textViews["compose.text"].firstMatch.exists ? app.textViews["compose.text"].firstMatch : app.textFields["compose.text"].firstMatch
        XCTAssertTrue(compose.waitForExistence(timeout: 10), "compose sheet")
        compose.tap(); compose.typeText("Check the sign-in copy")
        shot(app, "compose")
        app.buttons["Send"].firstMatch.tap()
        XCTAssertTrue(compose.waitForNonExistence(timeout: 10), "compose sheet closes after Send")
        XCTAssertTrue(inspector.waitForExistence(timeout: 10), "the new post's thread replaces it once topic.new answers")
        toPulse(app)
        let made = app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH 'pulse.post.' AND label CONTAINS 'Check the sign-in copy'")).firstMatch
        XCTAssertTrue(made.waitForExistence(timeout: 10), "the new post is a card")
        made.tap()
        XCTAssertTrue(inspector.waitForExistence(timeout: 10), "the new post's card opens its thread")
        toPulse(app)
        app.buttons["Activity"].firstMatch.tap()
        let row = app.descendants(matching: .any).matching(NSPredicate(format: "identifier BEGINSWITH 'activity.1a2b3c4d-5e6f70/'")).firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 10), "Activity has a Login form row")
        shot(app, "activity")
        row.tap()
        XCTAssertTrue(inspector.waitForExistence(timeout: 10), "an Activity row opens its post's thread")
        XCTAssertEqual(app.staticTexts["thread.title"].firstMatch.label, "Login form", "the Login form lead's thread, headed by its topic title")
        toPulse(app)
        app.buttons["Chief"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["thread.title"].firstMatch.waitForExistence(timeout: 10), "Chief opens the chief's thread")
        XCTAssertEqual(app.staticTexts["thread.title"].firstMatch.label, "Chief of staff", "the chief's thread")
        replyAndSend(app, "Status check", "Chief")
        app.staticTexts["Two topics are open:"].firstMatch.press(forDuration: 1.0)
        XCTAssertTrue(app.buttons["post.quote"].firstMatch.waitForExistence(timeout: 10), "a long-press in the chief's thread offers Quote")
        app.buttons["post.quote"].firstMatch.tap()
        let reply = app.textViews["reply.text"].firstMatch
        XCTAssertTrue(reply.waitForExistence(timeout: 10), "Quote opens the chief's Reply box")
        XCTAssertEqual(reply.value as? String, "> Two topics are open:\n\n", "the Reply box holds the passage as a quote")
        reply.typeText("Which first?")
        shot(app, "chief-quote")
        app.buttons["Send"].firstMatch.tap()
        XCTAssertTrue(reply.waitForNonExistence(timeout: 10), "the composer closes after Send")
        XCTAssertTrue(app.staticTexts.matching(label("Which first?")).firstMatch.waitForExistence(timeout: 10), "the reply shows in the chief's thread")
        toPulse(app)
        login.swipeLeft()
        app.buttons["pulse.swipe.done"].firstMatch.tap()
        XCTAssertTrue(login.waitForNonExistence(timeout: 20), "Done takes the Login form card off Active")
        filter(app, "Done")
        XCTAssertTrue(login.waitForExistence(timeout: 10), "the Done list holds the Login form card")
        XCTAssertEqual(login.value as? String, "Done", "a card just marked Done is done and not unread")
        XCTAssertLessThan(login.frame.minY, shipped.frame.minY, "the newest close first")
        shot(app, "pulse-done")
        login.swipeLeft()
        app.buttons["pulse.swipe.reopen"].firstMatch.tap()
        XCTAssertTrue(login.waitForNonExistence(timeout: 20), "Reopen takes the Login form card off Done")
        shipped.swipeLeft()
        app.buttons["pulse.swipe.reopen"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["Nothing done yet"].firstMatch.waitForExistence(timeout: 20), "an empty Done list says so")
        shot(app, "pulse-empty")
        filter(app, "Active")
        XCTAssertTrue(login.waitForExistence(timeout: 10), "Reopen returns the Login form card to Active")
        XCTAssertFalse((login.value as? String)?.contains("Unread") == true, "a card reopened here is read past its done bump")
    }
    /// The Login form thread's Summary: Dev's line, the fixed line and the hourglass clear of the chrome; the line opens and closes its report;
    /// Regenerate changes the line; Full thread and back.
    private func summaryOfLoginForm(_ app: XCUIApplication, _ inspector: XCUIElement) {
        func any(_ id: String) -> XCUIElement { app.descendants(matching: .any)[id].firstMatch }
        func made(_ text: String) -> XCUIElement { app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH 'summary.line.' AND label CONTAINS %@", text)).firstMatch }
        let line = made("I checked the + case and it passes."), redo = app.buttons["summary.redo"].firstMatch
        let report = app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'plus-address fixture'")).firstMatch
        XCTAssertTrue(line.waitForExistence(timeout: 10), "the thread opens on Summary, with Dev's line")
        XCTAssertTrue(line.label.contains("Summary"), "the line is marked as a summary: \(line.label)")
        let answer = made("Accepted, please write the last test.")
        XCTAssertTrue(answer.waitForExistence(timeout: 20), "the lead's answer has a line")
        XCTAssertEqual(answer.label, "Chief, Summary, Accepted, please write the last test.", "it is under the lead's name")
        XCTAssertEqual(any("summary.fixed").label, "Merged.")
        XCTAssertTrue(any("summary.busy").exists, "the hourglass shows while w1 is busy")
        XCTAssertTrue(min(redo.frame.height, line.frame.height) >= 43.5, "Regenerate \(redo.frame) and the line \(line.frame) take a 44 pt tap")
        assertApart(chrome(app) + ["summary.view", "summary.redo", "thread.title"].map { ($0, any($0).frame) } + [("line", line.frame), ("Reply", replyPill(app).frame)], "summary")
        shot(app, "summary")
        XCTAssertFalse(report.exists, "the report starts closed")
        line.tap()
        XCTAssertTrue(report.waitForExistence(timeout: 10) && line.isHittable, "a tap opens the report under its line")
        shot(app, "summary-open")
        line.tap()
        XCTAssertTrue(report.waitForNonExistence(timeout: 10), "a second tap closes it")
        let ready = XCTNSPredicateExpectation(predicate: NSPredicate(format: "isEnabled == true"), object: redo)
        XCTAssertEqual(XCTWaiter().wait(for: [ready], timeout: 10), .completed, "Regenerate is enabled once every line is made")
        redo.tap()
        XCTAssertTrue(made("Take 2: I checked the + case").waitForExistence(timeout: 10), "Regenerate makes the line again")
        app.buttons["Full thread"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts.matching(label("Workers w1 and w2 are on it")).firstMatch.waitForExistence(timeout: 10) && inspector.exists, "Full thread shows the transcript")
        app.buttons["Summary"].firstMatch.tap()
        XCTAssertTrue(made("I checked the + case").waitForExistence(timeout: 10), "Summary shows the line again")
    }
    /// Work outside a turn: a heading and a row per kind between Needs You and the posts, clear of the rail; a shell row opens its terminal,
    /// an agent row its Thread; only Active shows the section.
    func testRunningSection() throws {
        let app = XCUIApplication()
        app.launchEnvironment = ["OP_APP_DEMO": "1", "OP_APP_DEMO_RUNNING": "1"]
        app.launchArguments += ["-native.shell", "YES"]
        app.launch()
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.01)).tap() // lets the interruption monitor answer the permission prompt
        let kinds = ["overdue", "running", "waiting", "finished"]
        let headings = kinds.map { app.descendants(matching: .any)["pulse.running.heading.\($0)"].firstMatch }
        let rows = zip(["local/notes", "op-box1/shell-1", "local/pm-login", "op-box1/dev"], kinds).map { app.buttons["pulse.running.\($0).\($1)"].firstMatch }
        XCTAssertTrue(headings[0].waitForExistence(timeout: 20), "the Running section")
        let post = app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH 'pulse.post.'")).firstMatch
        // the list is taller than the screen and builds only what shows, so it is read page by page
        let all = [app.buttons["Allow"].firstMatch] + zip(headings, rows).flatMap { [$0, $1] } + [post]
        var order: [Int] = [], labels: [String] = []
        for page in 0..<4 where order.count < all.count {
            if page > 0 { drag(app, from: 0.7, to: 0.45) }
            let shown = all.indices.filter { all[$0].exists }.map { ($0, all[$0].frame.minY) }.sorted { $0.1 < $1.1 }.map(\.0)
            XCTAssertEqual(shown, shown.sorted(), "Needs You, each heading above its row, then the posts")
            for i in shown where !order.contains(i) {
                order.append(i)
                if let h = headings.first(where: { $0 === all[i] }) { labels.append(h.label) }
            }
        }
        XCTAssertEqual(order, Array(all.indices), "every heading and row, in order")
        XCTAssertEqual(labels, ["Overdue 1", "Running 1", "Waiting on 1", "Finished 1"])
        toTop(app)
        for o in [UIDeviceOrientation.portrait, .landscapeLeft] {
            if o != .portrait { turn(app, o, resizes: !isDuo) }
            let window = app.windows.firstMatch
            var shown: [(String, CGRect)] = []
            let fits = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in // retried: rows move while the device turns
                let w = window.frame
                shown = zip(kinds, rows).filter { $1.exists }.map { ($0, $1.frame) }
                return !shown.isEmpty && shown.allSatisfy { $1.height >= 44 && $1.minX >= w.minX && $1.maxX <= w.maxX }
            }, object: nil)
            XCTAssertEqual(XCTWaiter().wait(for: [fits], timeout: 15), .completed, "rows at least 44 pt high, inside \(window.frame): \(shown)")
            // iPhone Duo reports list rows as wide as the window, whatever they draw
            if !isDuo { assertApart(chrome(app) + (o == .portrait ? statusItems() : []) + shown, "running-\(o.rawValue)") }
            let screen = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
            screen.name = "shell-running-\(o == .portrait ? "portrait" : "landscape")"; screen.lifetime = .keepAlways; add(screen)
        }
        turn(app, .portrait, resizes: !isDuo)
        reach(app, rows[1])
        rows[1].tap()
        XCTAssertTrue(app.staticTexts["Live"].firstMatch.waitForExistence(timeout: 10), "shell-1's terminal, live")
        XCTAssertEqual(app.buttons.matching(NSPredicate(format: "label == 'Back'")).count, 1, "one Back")
        app.buttons["Back"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Activity"].firstMatch.waitForExistence(timeout: 10), "Back returns to Pulse")
        reach(app, rows[2])
        rows[2].tap()
        XCTAssertTrue(app.staticTexts["thread.title"].firstMatch.waitForExistence(timeout: 10), "pm-login's Thread")
        app.buttons["Pulse"].firstMatch.tap()
        toTop(app)
        for name in ["Unread", "Done", "All"] {
            filter(app, name)
            XCTAssertTrue(headings[0].waitForNonExistence(timeout: 10), "\(name) has no Running section")
        }
        filter(app, "Active")
        XCTAssertTrue(headings[0].waitForExistence(timeout: 10), "Active shows it again")
    }
    /// A long chat left scrolled up opens at its newest message again, clear of the Reply pill, after another chat was open;
    /// that chat's open question shows whole while the owner replies. A lead's chat with a worker's reply opens at its end too.
    func testChatOpensAtNewest() throws {
        let app = launch(native: true), login = card(app, "1a2b3c4d-5e6f70"), chief = app.buttons["Chief"].firstMatch
        let newest = app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'Line 60'")).firstMatch
        XCTAssertTrue(login.waitForExistence(timeout: 20), "the demo mesh's Login form post card")
        chief.tap()
        XCTAssertTrue(replyPill(app).waitForExistence(timeout: 10), "the chief's Thread")
        shot(app, "chief-links")
        replyAndSend(app, (1...60).map { "Line \($0)" }.joined(separator: "\n"), "Chief")
        app.scrollViews.containing(NSPredicate(format: "label CONTAINS 'Line 60'")).firstMatch.swipeDown()
        toPulse(app); login.tap()
        XCTAssertTrue(app.staticTexts.matching(label("Workers w1 and w2 are on it")).firstMatch.waitForExistence(timeout: 10), "the Login form transcript")
        let question = app.staticTexts["Which branch should the login fix (AB#8) land on?"].firstMatch, whole = question.frame.height
        XCTAssertTrue(app.links["AB#8"].firstMatch.waitForExistence(timeout: 10), "the open question links its work item, in a thread with no project")
        replyPill(app).tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 10), "Reply brings up the keyboard")
        XCTAssertEqual(question.frame.height, whole, accuracy: 1, "the open question shows whole above the Reply box")
        shot(app, "question-reply")
        app.buttons["Cancel"].firstMatch.tap()
        toPulse(app); chief.tap()
        XCTAssertTrue(newest.waitForExistence(timeout: 10), "the chief's transcript")
        let clear = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in
            newest.frame.maxY > app.windows.firstMatch.frame.midY && newest.frame.maxY <= self.replyPill(app).frame.minY
        }, object: nil)
        XCTAssertEqual(XCTWaiter().wait(for: [clear], timeout: 10), .completed, "the newest message \(newest.frame) ends just above Reply \(replyPill(app).frame)")
        shot(app, "chat-newest")
        toPulse(app); login.tap()
        replyAndSend(app, (1...60).map { "Line \($0)" }.joined(separator: "\n"), "Login form")
        toPulse(app); login.tap()
        let last = app.descendants(matching: .any)["thread.working"].firstMatch
        XCTAssertTrue(last.waitForExistence(timeout: 10), "Chief is working, the last row, below the worker's reply")
        let atEnd = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in last.exists && abs(self.replyPill(app).frame.minY - last.frame.maxY - 16) <= 2 }, object: nil)
        XCTAssertEqual(XCTWaiter().wait(for: [atEnd], timeout: 10), .completed, "the last row \(last.frame) ends 16 pt above Reply \(replyPill(app).frame)")
        shot(app, "lead-chat-newest")
    }
    /// Drags Pulse between two heights of the window, clear of the rail.
    private func drag(_ app: XCUIApplication, from: Double, to: Double) {
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.4, dy: from)).press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.4, dy: to)))
    }
    private func reach(_ app: XCUIApplication, _ row: XCUIElement) {
        for _ in 0..<4 where !(row.exists && row.isHittable) { drag(app, from: 0.7, to: 0.45) }
    }
    private func toTop(_ app: XCUIApplication) {
        let chip = app.buttons["pulse.filter.active"].firstMatch
        for _ in 0..<4 where !(chip.exists && chip.isHittable) { drag(app, from: 0.4, to: 0.8) }
    }
    /// Taps the filter chip `name`, with a screenshot `shot` of the row; the title stays Pulse.
    private func filter(_ app: XCUIApplication, _ name: String, shot name2: String? = nil) {
        let chip = app.buttons["pulse.filter.\(name.lowercased())"].firstMatch
        XCTAssertTrue(chip.waitForExistence(timeout: 10), "a chip for \(name)")
        chip.tap()
        let chosen = XCTNSPredicateExpectation(predicate: NSPredicate(format: "isSelected == true"), object: chip)
        XCTAssertEqual(XCTWaiter().wait(for: [chosen], timeout: 10), .completed, "\(name) is chosen")
        XCTAssertEqual(app.staticTexts["pulse.title"].firstMatch.label, "Pulse")
        if let name2 { shot(app, name2) }
    }
    /// Long-presses the briefing's login paragraph and taps `menu`; the compose sheet shows the quote, its ✕ drops it and keeps the typed text, Send makes a plain
    /// post; the paragraph menu then sends a Quote whose thread shows its block, which opens the briefing.
    private func quoteFromBriefing(_ app: XCUIApplication, _ menu: String, _ what: String) {
        let para = app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'Login form: one decision waits on you'")).firstMatch
        let preview = app.descendants(matching: .any)["compose.quote"].firstMatch, unquote = app.buttons["compose.unquote"].firstMatch
        func field() -> XCUIElement { app.textViews["compose.text"].firstMatch.exists ? app.textViews["compose.text"].firstMatch : app.textFields["compose.text"].firstMatch }
        func quote() {
            para.press(forDuration: 1.0)
            XCTAssertTrue(app.buttons[menu].firstMatch.waitForExistence(timeout: 10), "\(what): the long-press menu")
            app.buttons[menu].firstMatch.tap()
            XCTAssertTrue(preview.waitForExistence(timeout: 10), "\(what): the compose sheet shows the quote")
        }
        quote()
        if menu == "post.quoteall" {
            XCTAssertTrue(preview.staticTexts.matching(NSPredicate(format: "label CONTAINS 'Morning briefing' AND label CONTAINS 'Quotas: Claude 7 day'")).firstMatch.exists, "\(what): the preview holds the whole post")
        } else { shot(app, "quote-compose") }
        field().tap(); field().typeText("Draft stays")
        unquote.tap()
        XCTAssertTrue(preview.waitForNonExistence(timeout: 10), "\(what): the x drops the quote")
        XCTAssertTrue((field().value as? String)?.contains("Draft stays") == true, "\(what): the draft stays")
        app.buttons["Send"].firstMatch.tap()
        XCTAssertTrue(field().waitForNonExistence(timeout: 10), "\(what): Send closes the compose sheet")
        toPulse(app); card(app, "00000000-0000b1").tap()
        guard menu == "post.quote" else { return }
        quote()
        field().tap(); field().typeText("Can we simplify that?")
        app.buttons["Send"].firstMatch.tap()
        let block = app.descendants(matching: .any)["thread.quote"].firstMatch
        XCTAssertTrue(block.waitForExistence(timeout: 10), "\(what): the new thread shows the quote block")
        block.tap()
        XCTAssertTrue(app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'Login form: one decision waits on you'")).firstMatch.waitForExistence(timeout: 10), "\(what): the quote block opens the briefing")
    }
}
