import XCTest
@testable import OperatorCore
@testable import OperatorUI

final class SessionActivitySnapshotTests: XCTestCase {
    func testBusySessionUsesLastLineAndDeepLink() {
        let ref = SessionRef(node: "op-box1", name: "w1")
        let row = SessionRow(
            name: "w1",
            state: .busy,
            tool: "claude",
            title: "Fix login form",
            lastLine: "Bash: go test ./internal/page/..."
        )
        let snap = SessionActivitySnapshot.from(ref: ref, row: row)
        XCTAssertEqual(snap.state, "busy")
        XCTAssertEqual(snap.stateLabel, "busy")
        XCTAssertEqual(snap.detail, "Bash: go test ./internal/page/...")
        XCTAssertEqual(snap.link, "opapp://s/op-box1/w1")
        XCTAssertTrue(snap.isLive)
        XCTAssertEqual(SessionActivitySnapshot.symbolName(for: snap.state), "bolt.fill")
    }

    func testNeedsYouPrefersQuestionOverLastLine() {
        let ref = SessionRef(node: "local", name: "pm-login")
        let q = Question(id: "q1", question: "Which branch should this land on?", recommendation: "main")
        let row = SessionRow(
            name: "pm-login",
            state: .needsYou,
            tool: "claude",
            title: "Login form: PM",
            lastLine: "old line",
            questions: [q]
        )
        let snap = SessionActivitySnapshot.from(ref: ref, row: row)
        XCTAssertEqual(snap.state, "needs-you")
        XCTAssertEqual(snap.stateLabel, "needs you")
        XCTAssertEqual(snap.detail, "Asks you: Which branch should this land on?")
        XCTAssertEqual(snap.link, "opapp://s/local/pm-login")
        XCTAssertTrue(snap.isLive)
        XCTAssertEqual(SessionActivitySnapshot.symbolName(for: snap.state), "questionmark.bubble.fill")
    }

    func testEndedSessionAndFallbacks() {
        let ref = SessionRef(node: "local", name: "old-1")
        let ended = SessionRow(name: "old-1", state: .exited, tool: "claude")
        let snap = SessionActivitySnapshot.from(ref: ref, row: ended)
        XCTAssertEqual(snap.stateLabel, "ended")
        XCTAssertEqual(snap.detail, "Session ended")
        XCTAssertFalse(snap.isLive)
        XCTAssertEqual(SessionActivitySnapshot.symbolName(for: snap.state), "stop.circle.fill")
    }

    func testLongMultilineDetailIsNormalizedAndTruncated() {
        let ref = SessionRef(node: "local", name: "chat1")
        let long = "Line one\n" + String(repeating: "x", count: 200)
        let row = SessionRow(name: "chat1", state: .stalled, tool: "claude", lastLine: long)
        let snap = SessionActivitySnapshot.from(ref: ref, row: row)
        XCTAssertFalse(snap.detail.contains("\n"))
        XCTAssertEqual(snap.detail.count, SessionActivitySnapshot.maxDetailLength)
        XCTAssertTrue(snap.detail.hasSuffix("…"))
        XCTAssertEqual(SessionActivitySnapshot.symbolName(for: snap.state), "exclamationmark.triangle.fill")
    }

    func testFooterShowsStaleHintWhenClosed() {
        XCTAssertEqual(
            SessionActivitySnapshot.footer(node: "op-box1", mesh: "chief.ts.net", stale: false),
            "op-box1 · chief.ts.net"
        )
        XCTAssertEqual(
            SessionActivitySnapshot.footer(node: "op-box1", mesh: "chief.ts.net", stale: true),
            "op-box1 · open Operator to refresh"
        )
    }
}
