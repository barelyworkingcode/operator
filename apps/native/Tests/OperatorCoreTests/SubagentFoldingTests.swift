import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class SubagentFoldingTests: XCTestCase {
    private func live(_ page: MockPage) async throws -> MeshStore {
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        try await until { store.connection == .live && store.sessions["local"] != nil }
        return store
    }

    private func until(_ cond: @escaping @MainActor () -> Bool) async throws {
        let end = Date().addingTimeInterval(3)
        while !cond() {
            if Date() > end { XCTFail("timed out"); return }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
    }

    func testSubagentWireDecoding() throws {
        let raw = """
        {
          "name": "s1",
          "state": "idle",
          "entries": [
            {"n": 1, "kind": "tool", "tool": "Agent", "text": "Explore repo", "id": "call-1", "subagent": "Explore"}
          ],
          "first": 1,
          "last": 5,
          "total": 5,
          "folded": true,
          "has_earlier": false,
          "subagents": {
            "call-1": {
              "type": "Explore",
              "calls": 2,
              "total_calls": 3,
              "entries": 4,
              "bytes": 120,
              "running": true,
              "last": 5,
              "last_tool": "grep foo",
              "last_tool_n": 4
            }
          }
        }
        """
        let page = try JSONDecoder().decode(TranscriptPage.self, from: Data(raw.utf8))
        XCTAssertEqual(page.folded, true)
        XCTAssertEqual(page.hasEarlier, false)
        XCTAssertEqual(page.entries.first?.callID, "call-1")
        XCTAssertEqual(page.entries.first?.subagent, "Explore")
        let summary = try XCTUnwrap(page.subagents?["call-1"])
        XCTAssertEqual(summary.type, "Explore")
        XCTAssertEqual(summary.calls, 2)
        XCTAssertEqual(summary.totalCalls, 3)
        XCTAssertEqual(summary.entries, 4)
        XCTAssertEqual(summary.bytes, 120)
        XCTAssertEqual(summary.running, true)
        XCTAssertEqual(summary.last, 5)
        XCTAssertEqual(summary.lastTool, "grep foo")
        XCTAssertEqual(summary.lastToolN, 4)
    }

    func testFoldedTranscriptHidesChildrenAndExpandsOnDemand() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let ref = SessionRef(node: "local", name: "agent1")
        let entries = [
            TranscriptEntry(n: 1, kind: "user", text: "Check the codebase"),
            TranscriptEntry(n: 2, kind: "tool", text: "Explore codebase", tool: "Agent", callID: "call-sub1", subagent: "Explore"),
            TranscriptEntry(n: 3, kind: "tool", text: "rg pattern", tool: "Grep", callID: "call-child1", parent: "call-sub1"),
            TranscriptEntry(n: 4, kind: "assistant", text: "Found 3 matches.", parent: "call-sub1"),
            TranscriptEntry(n: 5, kind: "assistant", text: "All done checking."),
        ]
        await page.add(SessionRow(name: "agent1", state: .idle, tool: "claude"), entries: entries)
        let store = try await live(page)
        defer { store.stop() }

        store.opened(ref)
        try await until { store.transcripts[ref]?.count == 3 }

        XCTAssertEqual(store.transcripts[ref]?.map(\.n), [1, 2, 5])
        let summary = try XCTUnwrap(store.subagents[ref]?["call-sub1"])
        XCTAssertEqual(summary.type, "Explore")
        XCTAssertEqual(summary.calls, 1)
        XCTAssertEqual(summary.entries, 2)
        XCTAssertEqual(summary.bytes, "Found 3 matches.".utf8.count)
        XCTAssertEqual(summary.last, 4)

        let children = try await store.subagentEntries(ref, parent: "call-sub1")
        XCTAssertEqual(children.map(\.n), [3, 4])
        XCTAssertEqual(children.first?.tool, "Grep")
        XCTAssertEqual(children.last?.text, "Found 3 matches.")
    }

    func testFoldedIncrementalTailDoesNotResetOnSkippedChildNumbers() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let ref = SessionRef(node: "local", name: "agent2")
        await page.add(SessionRow(name: "agent2", state: .idle, tool: "claude"), entries: [
            TranscriptEntry(n: 1, kind: "user", text: "Start"),
            TranscriptEntry(n: 2, kind: "tool", text: "Run helper", tool: "Agent", callID: "call-h1", subagent: "Worker"),
        ])
        let store = try await live(page)
        defer { store.stop() }

        store.opened(ref)
        try await until { store.transcripts[ref]?.map(\.n) == [1, 2] }

        // Child entries 3 & 4 land inside the subagent, then top-level entry 5 lands.
        await page.appendEntry(ref, TranscriptEntry(n: 3, kind: "tool", text: "ls", tool: "Bash", parent: "call-h1"))
        await page.appendEntry(ref, TranscriptEntry(n: 4, kind: "assistant", text: "done", parent: "call-h1"))
        await page.appendEntry(ref, TranscriptEntry(n: 5, kind: "assistant", text: "Summary"))

        try await until { store.transcripts[ref]?.last?.n == 5 }
        XCTAssertEqual(store.transcripts[ref]?.map(\.n), [1, 2, 5], "folded child gap must not wipe earlier entries")
        XCTAssertEqual(store.subagents[ref]?["call-h1"]?.entries, 2)
    }

    func testDemoMeshHasFoldedSubagentEntries() async throws {
        let page = await MockPage.demo()
        let store = try await live(page)
        defer { store.stop() }

        let chief = SessionRef(node: "local", name: "chief")
        store.opened(chief)
        try await until { store.transcripts[chief]?.count == 3 }
        let chiefSummary = try XCTUnwrap(store.subagents[chief]?["call-demo-chief"])
        XCTAssertEqual(chiefSummary.type, "Explore")
        XCTAssertEqual(chiefSummary.calls, 1)
        XCTAssertEqual(chiefSummary.entries, 2)
        let chiefChildren = try await store.subagentEntries(chief, parent: "call-demo-chief")
        XCTAssertEqual(chiefChildren.count, 2)
    }
}
