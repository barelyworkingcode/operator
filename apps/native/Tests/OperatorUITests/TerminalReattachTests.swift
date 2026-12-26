#if canImport(SwiftUI) && canImport(SwiftTerm)
import Foundation
import SwiftTerm
import XCTest
@testable import OperatorCore
@testable import OperatorUI

@MainActor
final class TerminalReattachTests: XCTestCase {
    func eventually(_ what: String, timeout: Double = 5, _ cond: @escaping @MainActor () async -> Bool) async {
        let end = Date().addingTimeInterval(timeout)
        while !(await cond()) {
            if Date() > end { return XCTFail("timed out waiting for \(what)") }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
    }

    #if os(macOS)
    func testAnAttachedViewIgnoresTheBell() {
        let term = TerminalController()
        let v = TerminalView(frame: .zero, font: TerminalController.font(12))
        term.attach(v)
        defer { term.detach(leaving: false) }
        XCTAssertEqual(v.bellStyle, .none)
    }
    #endif

    func testANodeDropReattaches() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let row = SessionRow(name: "sh", state: .running, tool: "shell", terminal: true)
        await page.add(row)
        let ref = SessionRef(node: "local", name: "sh")
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        defer { store.stop() }
        await eventually("live") { store.connection == .live && store.row(ref) != nil }

        let term = TerminalController()
        let run = Task { await term.run(store: store, ref: ref, row: row, takesKeys: false) }
        defer { run.cancel() }
        let opens: @MainActor () async -> Int = { await page.received.filter { $0.contains("\"method\":\"terminal\"") }.count }
        await eventually("attached") { term.phase == .live || term.phase == .viewing }
        let first = await opens()
        XCTAssertEqual(first, 1)

        await page.dropTerminals(ref, code: "failed", message: "this terminal read too slowly, so it was dropped from local/sh")
        await eventually("a second terminal request") { await opens() == 2 }
        await eventually("attached again") { term.phase == .live || term.phase == .viewing }
    }
}
#endif
