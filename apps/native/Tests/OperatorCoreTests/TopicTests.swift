import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class TopicTests: XCTestCase {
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

    func testCreateTopicCreatesLeadAndRefreshes() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let store = try await live(page)
        defer { store.stop() }

        let rec = await store.createTopic(title: "Fix login")
        let created = try XCTUnwrap(rec)
        XCTAssertEqual(created.title, "Fix login")
        XCTAssertEqual(created.status, "open")
        let lead = try XCTUnwrap(created.lead)

        try await until {
            store.topics.contains(where: { $0.id == created.id }) &&
            store.row(SessionRef(node: "local", name: lead)) != nil
        }
        let group = store.groupsByTopic().first(where: { $0.id == created.id })
        XCTAssertNotNil(group)
        XCTAssertEqual(group?.title, "Fix login")
        XCTAssertEqual(group?.sessions.first?.ref, SessionRef(node: "local", name: lead))
        XCTAssertNil(store.groupsByTopic().first(where: { $0.id.isEmpty })?.sessions.first(where: { $0.ref.name == lead }),
                     "lead session with lead_of must not fall into No topic")
    }

    func testCreateTopicWithWorkflowAndIssue() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let store = try await live(page)
        defer { store.stop() }

        let rec = await store.createTopic(title: "Track 42", workflow: "op-dev", issue: 42)
        let created = try XCTUnwrap(rec)
        XCTAssertEqual(created.id, "op-dev-42")
        XCTAssertEqual(created.workflow, "op-dev")
        XCTAssertEqual(created.issue, 42)
    }

    func testCreateTopicRejectsEmptyTitleAndMismatchedWorkflowIssue() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let store = try await live(page)
        defer { store.stop() }

        let empty = await store.createTopic(title: "   ")
        XCTAssertNil(empty)
        XCTAssertNotNil(store.lastError)

        let mismatched = await store.createTopic(title: "Bad", workflow: "op-dev", issue: nil)
        XCTAssertNil(mismatched)
        XCTAssertNotNil(store.lastError)
    }

    func testCloseTopicMarksDoneAndStopsSessions() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let store = try await live(page)
        defer { store.stop() }

        let rec = await store.createTopic(title: "Release prep")
        let created = try XCTUnwrap(rec)
        let lead = try XCTUnwrap(created.lead)
        let leadRef = SessionRef(node: "local", name: lead)
        try await until { store.row(leadRef)?.state.isLive == true }

        let ok = await store.closeTopic(id: created.id)
        XCTAssertTrue(ok)
        try await until {
            store.topics.first(where: { $0.id == created.id })?.status == "done" &&
            store.row(leadRef)?.state.isLive == false
        }
        XCTAssertNil(store.groupsByTopic().first(where: { $0.id == created.id }))
    }

    func testCloseUnknownTopicFails() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let store = try await live(page)
        defer { store.stop() }

        let ok = await store.closeTopic(id: "missing-topic")
        XCTAssertFalse(ok)
        XCTAssertNotNil(store.lastError)
    }
}
