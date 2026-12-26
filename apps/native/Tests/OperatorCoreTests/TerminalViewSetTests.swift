import Foundation
import XCTest
@testable import OperatorCore

final class TerminalViewSetTests: XCTestCase {
    private let ref = SessionRef(node: "n1", name: "tui")

    func testPersistsAsNodeSlashName() throws {
        let d = try XCTUnwrap(UserDefaults(suiteName: "TerminalViewSetTests"))
        d.removePersistentDomain(forName: "TerminalViewSetTests")
        var s = TerminalViewSet()
        s.set(ref, on: true)
        s.save(d)
        XCTAssertEqual(d.stringArray(forKey: "terminalViews"), ["n1/tui"])
        XCTAssertTrue(TerminalViewSet.load(d).contains(ref))
    }

    private func attached(_ reason: String?) -> SessionRow {
        var r = SessionRow(name: "tui", state: .attached, tool: "claude")
        r.reason = reason
        return r
    }

    func testAutoEnablesWhenAttachedAndReadyAndClearsOnEndOrOffline() {
        var s = TerminalViewSet()
        XCTAssertTrue(s.reconcile(ref, row: attached("ready"), nodeOnline: true))
        XCTAssertTrue(s.contains(ref))
        XCTAssertTrue(s.reconcile(ref, row: attached("ready"), nodeOnline: false))
        XCTAssertFalse(s.contains(ref))
        s.set(ref, on: true)
        s.reconcile(ref, row: SessionRow(name: "tui", state: .exited, tool: "claude"), nodeOnline: true)
        XCTAssertFalse(s.contains(ref))

        var chat = TerminalViewSet()
        chat.reconcile(ref, row: attached("ready"), nodeOnline: true)
        chat.set(ref, on: false)
        XCTAssertFalse(chat.reconcile(ref, row: attached("ready"), nodeOnline: true))
        XCTAssertFalse(chat.contains(ref))
    }

    func testDisabledReason() {
        let live = SessionRow(name: "tui", state: .running, tool: "claude")
        let ended = SessionRow(name: "tui", state: .exited, tool: "claude")
        XCTAssertNil(TerminalViewSet.disabledReason(row: live, nodeOnline: true))
        XCTAssertNotNil(TerminalViewSet.disabledReason(row: live, nodeOnline: false))
        XCTAssertNotNil(TerminalViewSet.disabledReason(row: ended, nodeOnline: true))
    }
}
