import XCTest

final class ShellLayoutUITests: ShellUITestCase {
    /// Pulse, the Quotas sheet and the Login form lead's Thread, in portrait then landscape: chrome clear of content,
    /// the first message clear of the status bar, and a wide Reply pill left of the rail;
    /// on Pulse, the rail at the window's right edge, Quotas on the title row at the column edge, a plain preview;
    /// every tab's title in the same place and at the same height as Pulse's.
    func testShellLayout() throws {
        let app = launch(native: true)
        let chief = app.buttons["pulse.post.1a2b3c4d-5e6f70"].firstMatch, quotas = app.buttons["Quotas"].firstMatch
        XCTAssertTrue(chief.waitForExistence(timeout: 20), "the demo mesh's Login form post card")
        XCTAssertTrue(quotas.exists, "the demo mesh's quotas")
        let window = app.windows.firstMatch.frame, title = app.staticTexts["Pulse"].firstMatch.frame
        assertApart(chrome(app) + statusItems(), "pulse-portrait")
        let pulseButton = app.buttons["Pulse"].firstMatch, nodesButton = app.buttons["rail.nodes"].firstMatch
        XCTAssertTrue(window.contains(pulseButton.frame), "rail \(pulseButton.frame) inside \(window)")
        let side: CGFloat = window.width >= 700 ? 340 : 0 // Pulse is a sidebar this wide beside the other screens
        // the column's trailing edge; a card reports only its texts' extent. The detail column ends 48 pt, the rail, short of the window
        let edge = quotas.frame.maxX + (side == 0 ? 0 : window.width - side - 48)
        if isDuo { onCluster(pulseButton.frame, "pulse"); onCluster(app.buttons["Report a problem"].firstMatch.frame, "flag"); belowCluster(pulseButton.frame, app.buttons["More"].firstMatch.frame, window, "pulse") } else { XCTAssertGreaterThanOrEqual(pulseButton.frame.maxX, window.maxX - 16, "rail at the right edge of \(window)") }
        XCTAssertTrue(pulseButton.isSelected && !nodesButton.isSelected, "Pulse is the selected tab")
        if side > 0 {
            XCTAssertTrue(app.descendants(matching: .any)["empty.detail"].firstMatch.exists, "the empty detail pane")
            app.buttons["New Post"].firstMatch.tap()
            XCTAssertTrue(app.buttons["Cancel"].firstMatch.waitForExistence(timeout: 10), "its New Post opens the compose sheet")
            app.buttons["Cancel"].firstMatch.tap()
            XCTAssertTrue(app.buttons["Cancel"].firstMatch.waitForNonExistence(timeout: 10), "the compose sheet closes")
        }
        for (tab, button) in [("Nodes", nodesButton), ("Review", app.buttons["Review"].firstMatch)] {
            button.tap()
            XCTAssertTrue(button.isSelected && !pulseButton.isSelected, "\(tab) is the selected tab after the tap")
            XCTAssertTrue(app.scrollViews.firstMatch.staticTexts.firstMatch.waitForExistence(timeout: 10), "\(tab) shows text, not a blank column")
            let header = app.scrollViews.firstMatch.staticTexts[tab].firstMatch.frame
            XCTAssertEqual(header.minX, title.minX + side, accuracy: 0.5, "\(tab) title \(header) left as Pulse's \(title)")
            XCTAssertEqual(header.minY, title.minY, accuracy: 0.5, "\(tab) title \(header) top as Pulse's \(title)")
            XCTAssertEqual(header.height, title.height, accuracy: 0.5, "\(tab) title \(header) height as Pulse's \(title)")
            assertApart(chrome(app), "\(tab)-portrait")
            shot(app, tab.lowercased())
            if tab == "Nodes" {
                app.buttons["topics.session.op-box1/w1"].firstMatch.tap()
                XCTAssertTrue(app.staticTexts.matching(label("The check rejects")).firstMatch.waitForExistence(timeout: 10), "a topic's row opens w1's Thread")
                markdown(app)
                app.buttons["Back"].firstMatch.tap()
                XCTAssertTrue(app.scrollViews.firstMatch.staticTexts["Nodes"].firstMatch.waitForExistence(timeout: 10), "Back returns to Nodes")
            }
        }
        pulseButton.tap()
        XCTAssertTrue(chief.waitForExistence(timeout: 10), "Pulse tab again")
        XCTAssertTrue(title.minY <= quotas.frame.midY && quotas.frame.midY <= title.maxY, "Quotas \(quotas.frame) on the title row \(title)")
        XCTAssertTrue(chief.label.contains("login fix go to: main or release?"), "plain preview words: \(chief.label)")
        XCTAssertFalse(chief.label.contains("`") || chief.label.contains("**"), "Markdown stripped from the preview: \(chief.label)")
        for kind in ["Posted", "Updated"] { XCTAssertNotNil(chief.label.range(of: "\(kind) (now|[0-9]+[mhd])", options: .regularExpression), "\(kind) time on the bumped card: \(chief.label)") }
        XCTAssertEqual(app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH 'pulse.post.'")).count, 3, "three post cards: Active hides the done post")
        XCTAssertEqual(app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Chief,'")).count, 0, "no Chief card")
        let header = ["Chief", "Activity", "New post", "Quotas"].map { ($0, app.buttons[$0].firstMatch.frame) }
        for (name, f) in header { XCTAssertTrue(min(f.width, f.height) >= 43.5 && window.contains(f), "\(name) \(f) takes a 44 pt tap inside \(window)") }
        assertApart(header, "pulse-header")
        shot(app, "pulse")
        let hittable = XCTNSPredicateExpectation(predicate: NSPredicate(format: "isHittable == true"), object: quotas)
        XCTAssertEqual(XCTWaiter().wait(for: [hittable], timeout: 10), .completed, "Quotas button hittable")
        quotas.tap()
        let claude = app.staticTexts["Claude"].firstMatch
        XCTAssertTrue(claude.waitForExistence(timeout: 10), "Quotas sheet")
        let rows = [claude, app.staticTexts["Codex"].firstMatch] + app.staticTexts.matching(NSPredicate(format: "label ENDSWITH '%'")).allElementsBoundByIndex
        for r in rows { XCTAssertTrue(window.contains(r.frame), "\(r.label) \(r.frame) inside \(window)") }
        shot(app, "quotas")
        // a tap on the dimmed screen above a medium sheet closes it; a drag down is the fallback
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.4, dy: 0.12)).tap()
        if !claude.waitForNonExistence(timeout: 3) { app.coordinate(withNormalizedOffset: CGVector(dx: 0.4, dy: 0.55)).press(forDuration: 0.1, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.4, dy: 0.98))) }
        XCTAssertTrue(claude.waitForNonExistence(timeout: 10), "Quotas sheet closes")
        chief.tap()
        let reply = replyPill(app)
        XCTAssertTrue(reply.waitForExistence(timeout: 10), "Thread")
        thread(app, "portrait")
        if isDuo {
            let back = app.buttons["Back"].firstMatch.frame
            onCluster(back, "thread")
            belowCluster(back, app.buttons["More"].firstMatch.frame, window, "thread")
        }
        XCTAssertGreaterThanOrEqual(reply.frame.width, 0.6 * (window.width - side), "Reply pill width")
        if !isDuo { XCTAssertLessThanOrEqual(window.maxX - reply.frame.maxX, 64.5, "Reply pill \(reply.frame) ends near the right edge of \(window)") }
        XCTAssertEqual(reply.frame.maxX, edge, accuracy: 1, "Quotas in line with the Reply pill at the column edge")
        XCTAssertTrue(window.contains(reply.frame), "Reply pill inside the window")
        XCTAssertLessThanOrEqual(reply.frame.maxX, app.buttons["Pulse"].firstMatch.frame.minX, "Reply pill left of the rail")
        let first = app.staticTexts.matching(label("The login form rejects")).firstMatch.frame
        for (item, f) in statusItems() where f.minX < first.maxX && f.maxX > first.minX { XCTAssertGreaterThanOrEqual(first.minY, f.maxY, "thread-portrait-top: first message \(first) below status bar \(item) \(f)") }
        shot(app, "thread")
        // a worker's reply is a participant row: [...] shows the turn's entries, the badge opens the worker's Inspector
        let part = app.descendants(matching: .any)["thread.part"].firstMatch, more = app.buttons["part.more"].firstMatch
        XCTAssertTrue(part.waitForExistence(timeout: 10), "the demo post's Dev reply as a participant row")
        // the Dev reply is over 500 characters: Show more expands it to its last line
        let full = app.buttons["part.full"].firstMatch, tail = app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "fix/login-plus")).firstMatch
        for _ in 0..<4 where !full.isHittable { app.swipeUp() }
        XCTAssertFalse(tail.exists, "the collapsed reply hides its tail")
        full.tap()
        XCTAssertTrue(tail.waitForExistence(timeout: 10), "Show more shows the whole reply")
        XCTAssertEqual(full.label, "Show less")
        for _ in 0..<4 where !more.isHittable { app.swipeUp() }
        more.tap()
        XCTAssertTrue(app.descendants(matching: .any)["part.work"].firstMatch.waitForExistence(timeout: 10), "[...] shows the turn's work")
        shot(app, "thread-part")
        app.buttons["part.badge"].firstMatch.tap()
        XCTAssertTrue(app.descendants(matching: .any)["inspector.assistant"].firstMatch.waitForExistence(timeout: 10), "the badge opens Dev's Inspector")
        app.buttons["Back"].firstMatch.tap()
        XCTAssertTrue(reply.waitForExistence(timeout: 10), "Back returns to the thread")
        turn(app, .landscapeLeft, resizes: !isDuo)
        thread(app, "landscape")
        let wide = app.windows.firstMatch.frame
        for (name, f) in chrome(app) where name != "Quotas" { XCTAssertTrue(wide.contains(f), "thread-landscape: \(name) \(f) inside \(wide)") }
        shot(app, "thread")
        app.buttons["Pulse"].firstMatch.tap()
        XCTAssertTrue(chief.waitForExistence(timeout: 10))
        assertApart(chrome(app), "pulse-landscape")
        shot(app, "pulse")
        turn(app, .portrait, resizes: !isDuo) // the next test starts on a settled portrait window
    }
    /// A topic's window draws the sender's initial beside every message, in portrait and landscape, and so does a post with no lead;
    /// a worker's own Thread draws none. At the largest text size a Pulse avatar's letter stays inside its circle.
    func testThreadAvatars() throws {
        let app = launch(native: true), login = card(app, "1a2b3c4d-5e6f70")
        XCTAssertTrue(login.waitForExistence(timeout: 20), "the demo mesh's Login form post card")
        login.tap()
        avatars(app, "portrait")
        app.buttons["Pulse"].firstMatch.tap()
        let briefing = card(app, "00000000-0000b1")
        XCTAssertTrue(briefing.waitForExistence(timeout: 10), "the Morning briefing card")
        briefing.tap()
        XCTAssertTrue(avatar(app, "C").waitForExistence(timeout: 10), "a post with no lead shows its author's avatar")
        XCTAssertEqual(allAvatars(app).count, 1, "the briefing is one message")
        shot(app, "post-avatar")
        app.buttons["rail.nodes"].firstMatch.tap()
        app.buttons["topics.session.op-box1/w1"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts.matching(label("The check rejects")).firstMatch.waitForExistence(timeout: 10), "w1's own Thread")
        XCTAssertEqual(allAvatars(app).count, 0, "a Thread that is not a topic's shows no avatar")
        app.buttons["Pulse"].firstMatch.tap()
        XCTAssertTrue(login.waitForExistence(timeout: 10), "Pulse again")
        login.tap()
        XCTAssertTrue(replyPill(app).waitForExistence(timeout: 10), "the Login form Thread again")
        turn(app, .landscapeLeft, resizes: !isDuo) // last: a tap during the turn can miss
        avatars(app, "landscape")
        turn(app, .portrait, resizes: !isDuo)
        app.launchArguments += ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityXXXL"]
        app.launch()
        XCTAssertTrue(app.buttons["Quotas"].firstMatch.waitForExistence(timeout: 20), "Pulse at the largest text size")
        for _ in 0..<8 where !(login.exists && login.frame.minY < app.windows.firstMatch.frame.midY) {
            app.coordinate(withNormalizedOffset: CGVector(dx: 0.2, dy: 0.7)).press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.2, dy: 0.4)))
        }
        shot(app, "pulse-largest-text")
        letterInside(app, CGRect(x: 16, y: login.frame.minY + 6, width: 32, height: 32)) // the row's insets
    }
    /// A Pulse avatar is hidden from accessibility, so its pixels are read: 2 pt inside its edge the circle has no white from the letter.
    private func letterInside(_ app: XCUIApplication, _ f: CGRect) {
        let image = app.screenshot().image, k = image.scale, side = 64
        let c = CGContext(data: nil, width: side, height: side, bitsPerComponent: 8, bytesPerRow: side * 4, space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)
        guard let c, let avatar = image.cgImage?.cropping(to: f.applying(CGAffineTransform(scaleX: k, y: k))) else { return XCTFail("no picture of the avatar at \(f)") }
        c.draw(avatar, in: CGRect(x: 0, y: 0, width: side, height: side))
        let px = UnsafeRawBufferPointer(start: c.data, count: side * side * 4)
        let white = (0..<64).filter { i in
            let a = Double(i) * .pi / 32, at = (Int(32 + 28 * sin(a)) * side + Int(32 + 28 * cos(a))) * 4
            return px[at..<at + 3].allSatisfy { $0 > 200 }
        }
        XCTAssertTrue(white.isEmpty, "the letter stays inside its avatar \(f): white at \(white.count) of 64 points on its edge")
    }
    private func avatar(_ app: XCUIApplication, _ initial: String) -> XCUIElement { app.descendants(matching: .any)["thread.avatar.\(initial)"].firstMatch }
    private func allAvatars(_ app: XCUIApplication) -> XCUIElementQuery {
        app.descendants(matching: .any).matching(NSPredicate(format: "identifier BEGINSWITH 'thread.avatar.'"))
    }
    /// Drags the Thread down by part of its height until `e`, which is above what shows, is on screen below the header.
    private func scroll(_ app: XCUIApplication, to e: XCUIElement) {
        _ = e.waitForExistence(timeout: 3)
        let window = app.windows.firstMatch.frame // an element scrolled out of the window can still report hittable
        let title = app.staticTexts["thread.title"].firstMatch.frame
        for _ in 0..<15 where !(e.exists && window.contains(e.frame) && e.frame.minY >= title.maxY && e.isHittable) {
            app.coordinate(withNormalizedOffset: CGVector(dx: 0.4, dy: 0.35)).press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.4, dy: 0.6)))
        }
    }
    /// From the bottom of the Login form Thread up: each sender's avatar is a circle clear of its message, the badge and the rail.
    private func avatars(_ app: XCUIApplication, _ o: String) {
        let window = app.windows.firstMatch.frame, title = app.staticTexts["thread.title"].firstMatch, badge = app.buttons["part.badge"].firstMatch
        for (initial, name, text) in [("D", "Dev", "The + case passes"), ("C", "Chief", "Workers w1 and w2 are on it"), ("O", "you", "The login form rejects")] {
            let a = avatar(app, initial), body = app.staticTexts.matching(label(text)).firstMatch
            scroll(app, to: a)
            guard a.exists, body.exists else { XCTFail("\(o): no avatar \(initial) with its message"); continue }
            let f = a.frame
            XCTAssertEqual(a.label, name, "\(o): avatar \(initial) names its sender")
            XCTAssertEqual(f.width, f.height, accuracy: 0.5, "\(o): avatar \(initial) \(f) is a circle")
            XCTAssertGreaterThanOrEqual(f.width, 28, "\(o): avatar \(initial) size")
            XCTAssertTrue(window.contains(f), "\(o): avatar \(initial) \(f) inside \(window)")
            XCTAssertGreaterThanOrEqual(f.minY, title.frame.maxY, "\(o): avatar \(initial) \(f) below the title \(title.frame)")
            XCTAssertLessThanOrEqual(f.maxX, body.frame.minX, "\(o): avatar \(initial) \(f) left of its message \(body.frame)")
            var others = chrome(app).filter { $0.0 != "Quotas" }.map { ($0.0, $0.1) }
            if o == "portrait" { others += statusItems() }
            for (what, g) in others { assertApart([("avatar \(initial)", f), (what, g)], "thread-avatars-\(o)") }
            guard initial == "D" else { continue }
            XCTAssertLessThanOrEqual(f.maxX, badge.frame.minX, "\(o): avatar \(f) left of the badge \(badge.frame)")
            XCTAssertEqual(f.midY, badge.frame.midY, accuracy: 2, "\(o): avatar \(f) centred on the badge \(badge.frame)")
            let controls = ["part.badge", "part.full", "part.more"].map { ($0, app.buttons[$0].firstMatch.frame) }
            for (id, b) in controls { XCTAssertGreaterThanOrEqual(min(b.width, b.height), 43.5, "\(o): \(id) \(b) takes a 44 pt tap") }
            assertApart(controls, "thread-avatars-\(o)")
            shot(app, "thread-avatars-part")
        }
        shot(app, "thread-avatars")
    }
    /// In a status strip the rail's centre line is the status cluster's.
    private func onCluster(_ f: CGRect, _ screen: String) {
        let items = statusItems().map(\.1), mid = ((items.map(\.minX).min() ?? 0) + (items.map(\.maxX).max() ?? 0)) / 2
        XCTAssertEqual(f.midX, mid, accuracy: 2, "\(screen): rail \(f) centred on the status cluster \(items)")
    }
    /// In a status strip the rail capsule (its top and bottom buttons plus 6 pt of padding) starts 8 pt below the ring even with
    /// the location arrow showing, which adds a 9.7 pt row the simulator cannot draw, and is centred between there and the 34 pt home inset.
    /// The ring is drawn 37.7 pt across, centred in a larger element frame.
    private func belowCluster(_ top: CGRect, _ bottom: CGRect, _ window: CGRect, _ screen: String) {
        let ring = (statusItems().map(\.1).max { $0.maxY < $1.maxY }?.midY ?? 0) + 37.7 / 2, floor = ring + 9.7 + 8
        XCTAssertGreaterThanOrEqual(top.minY - 6 - ring, 17.5, "\(screen): rail top \(top.minY - 6) clears the ring (bottom \(ring)) and the arrow row")
        XCTAssertEqual((top.minY + bottom.maxY) / 2, (floor + window.maxY - 34) / 2, accuracy: 1, "\(screen): rail \(top)…\(bottom) centred below the cluster")
    }
    /// At the bottom the last message clears the chrome and the Reply pill; scrolled to the top, the first message clears the chrome.
    private func thread(_ app: XCUIApplication, _ o: String) {
        let last = app.staticTexts.matching(label("Workers w1 and w2 are on it")).firstMatch, first = app.staticTexts.matching(label("The login form rejects")).firstMatch
        scroll(app, to: last)
        XCTAssertTrue(last.exists, "the Login form lead's transcript")
        assertApart(chrome(app) + (o == "portrait" ? statusItems() : []) + [("Reply", replyPill(app).frame), ("last message", last.frame)], "thread-\(o)-bottom")
        app.scrollViews.firstMatch.swipeDown() // not `last`: the participant rows can scroll it out of view
        assertApart(chrome(app) + [("first message", first.frame)], "thread-\(o)-top")
    }
    /// w1's reply draws its heading, list, quote, rule and table with no raw marks; the table lines up, and a swipe shows its long cell whole.
    private func markdown(_ app: XCUIApplication) {
        let table = app.descendants(matching: .any)["markdown.table"].firstMatch, folder = app.staticTexts["Folder"].firstMatch, size = app.staticTexts["Size now"].firstMatch
        XCTAssertTrue(table.waitForExistence(timeout: 10), "the table")
        XCTAssertTrue(app.windows.firstMatch.frame.contains(table.frame), "the table \(table.frame) stays on screen")
        XCTAssertEqual(folder.frame.minY, size.frame.minY, accuracy: 0.5, "one header row")
        XCTAssertEqual(folder.frame.minX, app.staticTexts["~/Pictures"].firstMatch.frame.minX, accuracy: 0.5, "a leading column")
        XCTAssertEqual(size.frame.maxX, app.staticTexts["41 GB"].firstMatch.frame.maxX, accuracy: 0.5, "a trailing column")
        XCTAssertTrue(app.links["Downloads"].firstMatch.exists, "a link in a cell")
        XCTAssertTrue(app.staticTexts.matching(label("It is freeing space:")).firstMatch.exists, "a list item")
        for text in app.staticTexts.allElementsBoundByIndex.map(\.label) {
            XCTAssertFalse(["- ", "## ", ">", "---"].contains { text.hasPrefix($0) } || text.contains("|---") || text.contains("**"), "raw Markdown: \(text)")
        }
        shot(app, "markdown")
        table.swipeLeft()
        let long = app.staticTexts.matching(label("Photos and screen recordings")).firstMatch
        let whole = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in table.frame.minX <= long.frame.minX && long.frame.maxX <= table.frame.maxX }, object: nil)
        XCTAssertEqual(XCTWaiter().wait(for: [whole], timeout: 10), .completed, "the long cell \(long.frame) shows whole in \(table.frame)")
        XCTAssertGreaterThan(long.frame.height, folder.frame.height * 1.5, "the long cell wraps")
        shot(app, "markdown-swiped")
    }
    /// The Release notes lead's message links its references and leaves a pull request, inline code and a code block plain, in portrait
    /// and landscape; a long-press on it still quotes; the Inspector links none; a link leaves the app and the thread is there on return.
    func testIssueLinks() throws {
        let app = launch(native: true), notes = card(app, "00000000-0000b2")
        XCTAssertTrue(notes.waitForExistence(timeout: 20), "the demo mesh's Release notes post card")
        notes.tap()
        XCTAssertTrue(replyPill(app).waitForExistence(timeout: 10), "the Release notes Thread")
        issueLinks(app, "portrait")
        let message = app.links["AB#8"].firstMatch, whole = app.buttons["post.quoteall"].firstMatch
        message.press(forDuration: 1)
        XCTAssertTrue(whole.waitForExistence(timeout: 10), "a long-press on a message with links offers Quote whole post")
        whole.tap()
        let quoted = app.descendants(matching: .any)["compose.quote"].firstMatch
        XCTAssertTrue(quoted.waitForExistence(timeout: 10), "Quote whole post opens the sheet with the quote")
        app.buttons["Cancel"].firstMatch.tap()
        XCTAssertTrue(quoted.waitForNonExistence(timeout: 10), "the sheet closes")
        app.buttons["thread.inspector"].firstMatch.tap()
        XCTAssertTrue(app.descendants(matching: .any)["inspector.assistant"].firstMatch.waitForExistence(timeout: 10), "the Inspector")
        XCTAssertEqual(app.links.count, 0, "the Inspector links no reference")
        app.buttons["Back"].firstMatch.tap()
        XCTAssertTrue(replyPill(app).waitForExistence(timeout: 10), "Back returns to the thread")
        turn(app, .landscapeLeft, resizes: !isDuo)
        issueLinks(app, "landscape")
        turn(app, .portrait, resizes: !isDuo)
        let first = app.links["#7"].firstMatch
        scroll(app, to: first)
        first.tap()
        let left = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in app.state != .runningForeground }, object: nil)
        XCTAssertEqual(XCTWaiter().wait(for: [left], timeout: 15), .completed, "a tap on #7 opens it outside the app")
        app.activate()
        XCTAssertTrue(first.waitForExistence(timeout: 10), "the thread is still there on return")
        XCTAssertEqual(app.staticTexts["thread.title"].firstMatch.label, "Release notes")
    }
    /// The Release notes message links exactly its three references, each on screen and clear of the chrome, the status bar and the Reply pill.
    private func issueLinks(_ app: XCUIApplication, _ o: String) {
        let names = ["#7", "AB#8", "widgets#12"], window = app.windows.firstMatch.frame
        scroll(app, to: app.links["#7"].firstMatch)
        XCTAssertEqual(app.links.allElementsBoundByIndex.map(\.label), names, "\(o): the links; #9, #4 and #5 stay plain")
        for text in ["PR #9", "#4 is an example", "#5 stays plain"] {
            XCTAssertTrue(app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", text)).firstMatch.exists, "\(o): \(text) shows")
        }
        let code = app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'make notes' AND label CONTAINS '#5 stays plain'")).firstMatch
        XCTAssertTrue(code.exists, "\(o): the code block is whole")
        XCTAssertEqual(app.staticTexts.matching(NSPredicate(format: "label CONTAINS '```'")).count, 0, "\(o): no text shows a fence")
        var others = chrome(app).filter { $0.0 != "Quotas" } + [("Reply", replyPill(app).frame), ("title", app.staticTexts["thread.title"].firstMatch.frame)]
        if o == "portrait" { others += statusItems() }
        for name in names {
            let f = app.links[name].firstMatch.frame
            XCTAssertTrue(window.contains(f), "\(o): \(name) \(f) inside \(window)")
            for other in others { assertApart([(name, f), other], "issue-links-\(o)") }
        }
        shot(app, "issue-links")
    }
}
