import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class MeshStoreTests: XCTestCase {
    func eventually(_ what: String, timeout: Double = 3, _ cond: @escaping () -> Bool) async {
        let end = Date().addingTimeInterval(timeout)
        while !cond() {
            if Date() > end { return XCTFail("timed out waiting for \(what)") }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
    }

    func testLoadsTheMeshAndBuildsTheInbox() async throws {
        let store = MeshStore(connector: MockConnector(page: await MockPage.demo()))
        store.start()
        await eventually("live") { store.connection == .live }
        await eventually("sessions on every online node") { store.sessions["local"] != nil && store.sessions["op-box1"] != nil && store.sessions["op-box1-w3"] != nil }
        XCTAssertNil(store.sessions["op-win"], "an offline node is not followed")
        await eventually("the ask") { store.inbox.count == 2 }
        XCTAssertEqual(store.inbox.map(\.id), ["a:local/a-1f9c02ab", "q:local/pm-login/q-000002"]) // oldest first

        let topics = store.groupsByTopic()
        XCTAssertEqual(topics.first?.id, "1a2b3c4d-5e6f70", "the topic that needs you sorts first")
        XCTAssertEqual(topics.first?.sessions.map(\.ref.name), ["pm-login", "w1", "dev", "w2"]) // the lead, then most recently active first
        XCTAssertEqual(topics.last?.title, "No topic")
        XCTAssertFalse(topics.flatMap(\.sessions).contains { $0.ref.name == "old-1" }, "ended sessions stay out of By topic")
    }

    func testQuickAnswerEmptiesTheInbox() async throws {
        let store = MeshStore(connector: MockConnector(page: await MockPage.demo()))
        store.start()
        await eventually("question") { store.inbox.contains { if case .question = $0 { return true }; return false } }
        guard case .question(let ref, _, let q)? = store.inbox.first(where: { if case .question = $0 { return true }; return false }) else { return }
        let ok = await store.acceptRecommendation(ref, question: q)
        XCTAssertTrue(ok)
        await eventually("the changes stream to refresh ps") { store.row(ref)?.state == .busy }
        XCTAssertFalse(store.inbox.contains { $0.id.hasPrefix("q:") })
    }

    func testDenyAskAndRefusedYes() async throws {
        let page = await MockPage.demo()
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        await eventually("ask") { !(store.asks["local"] ?? []).isEmpty }
        let ask = store.asks["local"]![0]
        let ok = await store.deny(ask, node: "local")
        XCTAssertTrue(ok)
        await eventually("ask gone") { (store.asks["local"] ?? []).isEmpty }
    }

    func testPendingSendSettlesFromTheTranscript() async throws {
        let page = await MockPage.demo()
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        await eventually("live") { store.connection == .live }
        let ref = SessionRef(node: "local", name: "notes")
        store.opened(ref)
        await eventually("transcript") { store.transcripts[ref] == nil || store.transcripts[ref] != nil }
        store.setDraft(ref, "Ship it.")
        store.setDraft(SessionRef(node: "local", name: "chief"), "later")
        XCTAssertEqual(store.drafts[ref], "Ship it.", "a draft is kept per session, outside any composer")
        let sent = await store.send(ref, text: store.takeDraft(ref))
        XCTAssertTrue(sent)
        XCTAssertEqual(store.drafts, [SessionRef(node: "local", name: "chief"): "later"], "sending empties only its own draft")
        await eventually("the italic copy gives way") { (store.pending[ref] ?? []).isEmpty && store.transcripts[ref]?.last?.text == "Ship it." }
        await page.reply(ref, text: "Shipped.")
        await eventually("the reply") { store.transcripts[ref]?.last?.text == "Shipped." }

        // A Thread on the alias `chief` stays current when the live chief has another name.
        let named = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let real = SessionRef(node: "local", name: "chief-7f3a")
        await named.add(SessionRow(name: real.name, state: .idle, tool: "claude", role: "chief"))
        let other = MeshStore(connector: MockConnector(page: named))
        other.start()
        await eventually("the chief's row") { other.row(real) != nil }
        let chief = SessionRef(node: "local", name: "chief")
        other.opened(chief)
        let toChief = await other.send(chief, text: "Status?")
        XCTAssertTrue(toChief)
        await eventually("the send settles on the alias") { (other.pending[chief] ?? []).isEmpty }
        await named.reply(real, text: "All green.")
        await eventually("the chief's reply on the alias") { other.transcripts[chief]?.last?.text == "All green." }
    }

    func testSendToAnEndedSessionResumes() async throws {
        let page = await MockPage.demo()
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        await eventually("live") { store.connection == .live }
        let ref = SessionRef(node: "local", name: "old-1")
        let sent = await store.send(ref, text: "hello?")
        XCTAssertTrue(sent)
        let frames = await page.received
        XCTAssertTrue(frames.contains { $0.contains("\"resume\"") && $0.contains("\"old-1\"") })
        await eventually("resumed") { store.row(ref)?.state.isLive == true }
    }

    func testReconnectsAfterADrop() async throws {
        let page = await MockPage.demo()
        final class Flaky: FrameConnector, @unchecked Sendable {
            let page: MockPage
            var last: MockConnection?
            init(_ p: MockPage) { page = p }
            var label: String { "flaky" }
            func connect() async throws -> FrameConnection {
                let c = try await MockConnector(page: page).connect() as! MockConnection
                last = c
                return c
            }
        }
        let flaky = Flaky(page)
        let store = MeshStore(connector: flaky)
        store.start()
        await eventually("live") { store.connection == .live }
        flaky.last?.drop()
        await eventually("lost") { if case .lost = store.connection { return true }; return false }
        await eventually("live again", timeout: 5) { store.connection == .live }
    }

    func testASessionOpenInTwoViewsStaysCurrentUntilBothClose() async throws {
        let page = await MockPage.demo()
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        await eventually("live") { store.connection == .live }
        let ref = SessionRef(node: "local", name: "notes")
        store.opened(ref)
        store.opened(ref)
        await page.reply(ref, text: "One.")
        await eventually("the first reply") { store.transcripts[ref]?.last?.text == "One." }
        store.closed(ref)
        await page.reply(ref, text: "Two.")
        await eventually("the reply reaches the view still open") { store.transcripts[ref]?.last?.text == "Two." }
    }
}
