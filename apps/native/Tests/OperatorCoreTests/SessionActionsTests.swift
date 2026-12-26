import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class SessionActionsTests: XCTestCase {
    private let chat = SessionRef(node: "local", name: "chat")
    private let term = SessionRef(node: "local", name: "term")

    private func live(_ page: MockPage) async throws -> MeshStore {
        await page.add(SessionRow(name: "chat", state: .idle, tool: "claude", title: "first prompt"))
        await page.add(SessionRow(name: "term", state: .exited, tool: "shell", terminal: true))
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        try await until { store.connection == .live && store.sessions["local"]?.count == 2 }
        return store
    }

    private func until(_ cond: @escaping @MainActor () -> Bool) async throws {
        let end = Date().addingTimeInterval(3)
        while !cond() {
            if Date() > end { return XCTFail("timed out") }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
    }

    private func sent(_ page: MockPage, _ method: String) async -> JSONValue? {
        for text in await page.received.reversed() {
            let v = try? JSONDecoder.op.decode(JSONValue.self, from: Data(text.utf8))
            if v?["method"]?.stringValue == method { return v?["params"] }
        }
        return nil
    }

    func testSlashListDecodesAndFiltersAsThePage() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let store = try await live(page)
        defer { store.stop() }

        let hints = await store.slashCommands(chat)
        XCTAssertEqual(hints.map(\.name), ["clear", "compact", "context"])
        let params = await sent(page, "slash")
        XCTAssertEqual(params?["name"]?.stringValue, "chat")
        XCTAssertEqual(params?["list"]?.boolValue, true)

        XCTAssertEqual(SlashList.matches(hints, text: "/co").map(\.name), ["compact", "context"])
        XCTAssertEqual(SlashList.matches(hints, text: "/").count, 3)
        let compact = try XCTUnwrap(hints.first { $0.name == "compact" })
        XCTAssertEqual(compact.usage, "/compact [instructions]")
        XCTAssertEqual(compact.fill, "/compact ")

        let wire = #"{"name":"chat","adapter":"claude-stream-json","commands":[{"name":"stop","args":"none","summary":"Stop","source":"op"},{"name":"review","args":"required","arg":"pr","summary":"Review a PR"}]}"#
        let list = try JSONDecoder().decode(SlashList.self, from: Data(wire.utf8))
        XCTAssertEqual(list.hints.map(\.usage), ["/review <pr>"])
    }

    func testRenameKillAndClear() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let store = try await live(page)
        defer { store.stop() }

        let renamed = await store.rename(chat, title: " Release notes ")
        XCTAssertTrue(renamed)
        let renameParams = await sent(page, "rename")
        XCTAssertEqual(renameParams?["title"]?.stringValue, "Release notes")
        try await until { store.row(self.chat)?.title == "Release notes" }

        let cleared = await store.clear(term)
        XCTAssertTrue(cleared)
        XCTAssertNil(store.row(term))

        let killed = await store.kill(chat)
        XCTAssertTrue(killed)
        let killParams = await sent(page, "kill")
        XCTAssertEqual(killParams, .object(["name": .string("chat")]))
        try await until { store.sessions["local"]?.isEmpty == true }
    }

    func testReopenTopicGoalsAndRefusals() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.addGoal(Goal(id: "g1", text: "Ship the preview", createdAt: "2026-12-01T10:00:00Z"))
        await page.addRefusal(Refusal(at: "2026-12-05T09:00:00Z", caller: "worker w1", method: "release.add", target: "0.42.0", outcome: "refused"))
        let store = try await live(page)
        defer { store.stop() }

        let created = await store.createTopic(title: "Login")
        let rec = try XCTUnwrap(created)
        let closed = await store.closeTopic(id: rec.id)
        XCTAssertTrue(closed)
        try await until { store.topics.first { $0.id == rec.id }?.status == "done" }
        let reopened = await store.reopenTopic(id: rec.id)
        XCTAssertTrue(reopened)
        let reopenParams = await sent(page, "topic.reopen")
        XCTAssertEqual(reopenParams, .object(["id": .string(rec.id)]))
        try await until { store.topics.first { $0.id == rec.id }?.status == "open" }

        let goals = await store.goals()
        XCTAssertEqual(goals, [Goal(id: "g1", text: "Ship the preview", createdAt: "2026-12-01T10:00:00Z")])
        let listed = await store.refusals()
        let refusals = try XCTUnwrap(listed)
        XCTAssertEqual(refusals.map(\.method), ["release.add"])
        XCTAssertEqual(refusals.first?.caller, "worker w1")
    }

    func testMockupsFollowAndDocumentURL() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let store = try await live(page)
        defer { store.stop() }

        let pane = await page.openMockup(slug: "inbox-card", title: "Inbox card")
        try await until { store.mockups == [pane] }
        XCTAssertTrue(pane.url.hasPrefix("/mockups/"))

        let base = try XCTUnwrap(URL(string: "https://op-chief.example.ts.net:8443/"))
        let doc = try XCTUnwrap(pane.documentURL(base: base))
        XCTAssertEqual(doc.absoluteString, "https://op-chief.example.ts.net:8443" + pane.url)
        let sibling = try XCTUnwrap(URL(string: "style.css", relativeTo: doc)?.absoluteURL)
        XCTAssertTrue(pane.allows(sibling, base: base))

        let renewed = await store.renewMockup(pane)
        XCTAssertTrue(renewed)
        try await until { store.mockups.first.map { $0.url != pane.url } == true }

        let wire = #"{"panes":[{"id":"m2","slug":"a","title":"A","url":"/mockups/0123/a/index.html"}],"focus":{"session":"local/chief","seq":3}}"#
        let ev = try JSONDecoder().decode(MockupsEvent.self, from: Data(wire.utf8))
        XCTAssertEqual(ev.panes.map(\.id), ["m2"])
        XCTAssertEqual(ev.focus?.seq, 3)
    }
}
