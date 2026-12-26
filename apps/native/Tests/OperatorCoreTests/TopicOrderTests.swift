import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class TopicOrderTests: XCTestCase {
    private func member(_ name: String, leadOf: String? = nil, last: String? = nil, since: String? = nil) -> (ref: SessionRef, row: SessionRow) {
        var r = SessionRow(name: name, state: .idle, tool: "claude", leadOf: leadOf, since: since)
        r.lastMessageAt = last
        return (SessionRef(node: "local", name: name), r)
    }

    func testLeadFirstThenMostRecentFirst() async {
        let members = [
            member("old", last: "2026-01-01T10:00:00Z"),
            member("new", last: "2026-01-03T10:00:00Z"),
            member("lead", leadOf: "t1", last: "2025-12-01T10:00:00Z"),
            member("mid", since: "2026-01-02T10:00:00Z"),
        ]
        let names = MeshStore.topicOrdered(members, topic: "t1", leadName: "lead").map(\.ref.name)
        XCTAssertEqual(names, ["lead", "new", "mid", "old"])
    }

    func testLeadFoundByTopicRecordName() async {
        let members = [member("w", last: "2026-01-03T10:00:00Z"), member("pm", last: "2026-01-01T10:00:00Z")]
        XCTAssertEqual(MeshStore.topicOrdered(members, topic: "t1", leadName: "pm").map(\.ref.name), ["pm", "w"])
    }

    /// Over the wire: what waits on the owner, then what works, then the rest; a done topic's live session is in no topic.
    func testTopicSections() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local", online: true)])
        let wire = #"{"topics": [{"id": "ended", "title": "ended", "status": "open", "waiting_on_owner": true}, {"id": "empty", "title": "empty", "status": "open"}]}"#
        for t in try JSONDecoder().decode(TopicsResult.self, from: Data(wire.utf8)).topics { await page.addTopic(t) }
        for (id, status) in [("asked", "open"), ("stuck", "open"), ("shell", "open"), ("shut", "done")] {
            await page.addTopic(TopicRecord(id: id, title: id, status: status))
        }
        await page.add(SessionRow(name: "a", state: .idle, topic: "asked"))
        var ask = Ask(id: "a-1", session: "a", command: "op release add", effect: nil)
        ask.topic = "asked"
        await page.addAsk(ask)
        await page.add(SessionRow(name: "s", state: .stalled, topic: "stuck"))
        await page.add(SessionRow(name: "sh", state: .running, terminal: true, topic: "shell"))
        await page.add(SessionRow(name: "gone", state: .exited, topic: "shell"))
        await page.add(SessionRow(name: "late", state: .busy, topic: "shut"))
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        let end = Date().addingTimeInterval(3)
        while store.topics.isEmpty, Date() < end { try await Task.sleep(nanoseconds: 10_000_000) }
        let s = store.topicSections()
        XCTAssertEqual(Set(s.needsYou.map(\.id)), ["ended", "asked"])
        XCTAssertEqual(s.working.map(\.id), ["stuck"])
        XCTAssertEqual(s.quiet.map(\.id), ["shell", "empty"], "a topic with no session comes last")
        XCTAssertEqual(s.quiet.map { $0.sessions.map(\.ref.name) }, [["sh"], []])
        XCTAssertEqual(s.loose.map(\.ref.name), ["late"])
    }
}
