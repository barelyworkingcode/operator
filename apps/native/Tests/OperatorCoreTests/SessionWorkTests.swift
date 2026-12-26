import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class SessionWorkTests: XCTestCase {
    func live(_ page: MockPage) async throws -> MeshStore {
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        try await until { store.connection == .live && store.sessions["local"] != nil }
        return store
    }

    func until(_ cond: @escaping () -> Bool) async throws {
        let end = Date().addingTimeInterval(3)
        while !cond() {
            if Date() > end { return XCTFail("timed out") }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
    }

    func testScrollingUpReadsOlderEntries() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let entries = (1...450).map { TranscriptEntry(n: $0, kind: $0 % 2 == 0 ? "assistant" : "user", text: "e\($0)") }
        await page.add(SessionRow(name: "long", state: .idle), entries: entries)
        let store = try await live(page)
        defer { store.stop() }
        let ref = SessionRef(node: "local", name: "long")
        store.opened(ref)
        try await until { store.transcripts[ref]?.count == 200 }
        XCTAssertEqual(store.transcripts[ref]?.first?.n, 251, "the tail first")
        XCTAssertTrue(store.hasOlder(ref))

        var read = await store.loadOlder(ref)
        XCTAssertTrue(read)
        XCTAssertEqual(store.transcripts[ref]?.map(\.n), Array(151...450))
        read = await store.loadOlder(ref, limit: 200)
        XCTAssertTrue(read)
        XCTAssertEqual(store.transcripts[ref]?.first?.n, 1)
        XCTAssertFalse(store.hasOlder(ref))
        read = await store.loadOlder(ref)
        XCTAssertFalse(read)
        XCTAssertEqual(store.transcripts[ref]?.map(\.n), Array(1...450), "in order, no repeats")
    }

    func testStartStopResume() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.addProject(ProjectInfo(name: "login", dir: "/src/login", tool: "claude"))
        let store = try await live(page)
        defer { store.stop() }

        let projects = await store.projects()
        XCTAssertEqual(projects.map(\.name), ["login"])
        let started = await store.startSession(project: "login")
        let ref = try XCTUnwrap(started)
        try await until { store.row(ref)?.state == .idle }

        let fromDir = await store.startSession(dir: "/tmp/x", tool: "claude")
        XCTAssertNotNil(fromDir)

        let stopped = await store.stopSession(ref)
        XCTAssertTrue(stopped)
        try await until { store.row(ref)?.state == .exited }
        let resumed = await store.resume(ref)
        XCTAssertTrue(resumed)
        try await until { store.row(ref)?.state == .idle }

        let none = await store.startSession(project: "nope")
        XCTAssertNil(none)
        XCTAssertNotNil(store.lastError)
    }
}
