import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class WorkspaceStateTests: XCTestCase {
    let a = SessionRef(node: "local", name: "a")
    let b = SessionRef(node: "local", name: "b")
    let c = SessionRef(node: "box", name: "c")

    func testOpenAddsAPaneBesideAPinnedOneAndFocusesAnOpenOne() async {
        let w = WorkspaceState()
        w.open(a)
        XCTAssertEqual(w.panes.map(\.sessionID), [a])
        XCTAssertTrue(w.panes[0].pinned, "a new pane starts pinned")
        w.open(b)
        XCTAssertEqual(w.panes.map(\.sessionID), [a, b], "opening another session opens alongside")
        w.open(a)
        XCTAssertEqual(w.panes.map(\.sessionID), [a, b], "an open session is focused, not opened again")
        XCTAssertEqual(w.focusedPane?.sessionID, a)
        w.openInNewPane(c)
        XCTAssertEqual(w.panes.map(\.sessionID), [a, b, c])
        XCTAssertEqual(w.focusedPane?.sessionID, c)
    }

    func testUnpinnedPaneIsReplacedByOpen() async {
        let w = WorkspaceState()
        w.open(a)
        w.togglePin(w.panes[0].id)
        w.open(b)
        XCTAssertEqual(w.panes.map(\.sessionID), [b])
        XCTAssertFalse(w.panes[0].pinned)
        XCTAssertEqual(w.focusedPane?.sessionID, b)
    }

    func testZoomAndUnzoom() async {
        let w = WorkspaceState()
        w.open(a)
        w.openInNewPane(b)
        let first = w.panes[0].id
        w.toggleZoom(first)
        XCTAssertEqual(w.zoomedPaneID, first)
        XCTAssertEqual(w.focusedPaneID, first)
        w.toggleZoom(first)
        XCTAssertNil(w.zoomedPaneID)
        w.toggleZoom(first)
        w.unzoom()
        XCTAssertNil(w.zoomedPaneID)
    }

    func testCloseMovesFocusAndZoom() async {
        let w = WorkspaceState()
        w.open(a)
        w.openInNewPane(b)
        w.openInNewPane(c)
        let middle = w.panes[1].id
        w.focus(middle)
        w.toggleZoom(middle)
        w.close(middle)
        XCTAssertEqual(w.panes.map(\.sessionID), [a, c])
        XCTAssertEqual(w.focusedPane?.sessionID, c)
        XCTAssertNil(w.zoomedPaneID)
    }

    func testFocusNextAndPreviousWrap() async {
        let w = WorkspaceState()
        w.open(a)
        w.openInNewPane(b)
        w.openInNewPane(c)
        w.focusNext()
        XCTAssertEqual(w.focusedPane?.sessionID, a)
        w.focusPrevious()
        XCTAssertEqual(w.focusedPane?.sessionID, c)
        w.focusPrevious()
        XCTAssertEqual(w.focusedPane?.sessionID, b)
    }

    func testMoveReordersAndRatiosClamp() async {
        let w = WorkspaceState()
        w.open(a)
        w.openInNewPane(b)
        w.openInNewPane(c)
        w.move(paneID: w.panes[2].id, toIndex: 0)
        XCTAssertEqual(w.panes.map(\.sessionID), [c, a, b])
        w.setColumnRatio(0.95)
        w.setRowRatio(0.1, column: 1)
        XCTAssertEqual(w.columnRatio, 0.8)
        XCTAssertEqual(w.rowRatios, [0.5, 0.2])
    }
}
