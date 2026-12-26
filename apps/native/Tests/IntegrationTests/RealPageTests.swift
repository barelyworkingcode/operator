import Foundation
import XCTest
@testable import OperatorCore

/// OperatorCore against a real op page: a dev node in a scratch HOME, signed in by key link.
/// `scripts/integration.sh` builds op and the stand-in, starts the node and the sessions, and sets:
///   OP_PAGE_LINK  the link `op page link` prints
///   OP_INT_CHAT   a stand-in chat session on node `local` (default chat1)
///   OP_INT_TERM   a terminal tool session: the stand-in `term` under the terminal adapter (default term1)
///   OP_INT_TUI    a chat tool started with --terminal, in its terminal UI (default tui1)
///   OP_INT_MEDIA  a stand-in chat with an image from the owner and two tool calls, one failed (default media1)
/// Every test skips when OP_PAGE_LINK is unset, so a plain `swift test` stays offline.
@MainActor
final class RealPageTests: XCTestCase {
    var env: [String: String] { ProcessInfo.processInfo.environment }
    var chat: SessionRef { SessionRef(node: "local", name: env["OP_INT_CHAT"] ?? "chat1") }
    var term: SessionRef { SessionRef(node: "local", name: env["OP_INT_TERM"] ?? "term1") }
    var tui: SessionRef { SessionRef(node: "local", name: env["OP_INT_TUI"] ?? "tui1") }
    var media: SessionRef { SessionRef(node: "local", name: env["OP_INT_MEDIA"] ?? "media1") }

    func endpoint() async throws -> PageEndpoint {
        guard let link = env["OP_PAGE_LINK"], !link.isEmpty else { throw XCTSkip("OP_PAGE_LINK is unset: run scripts/integration.sh") }
        return try await PageSignIn.signIn(keyLink: link)
    }

    func eventually(_ what: String, timeout: Double = 15, _ cond: @escaping () -> Bool) async throws {
        let end = Date().addingTimeInterval(timeout)
        while !cond() {
            if Date() > end {
                XCTFail("timed out waiting for \(what)")
                throw CancellationError()
            }
            try await Task.sleep(nanoseconds: 20_000_000)
        }
    }

    func testSignInGivesTheKeyCookie() async throws {
        let ep = try await endpoint()
        XCTAssertTrue(ep.cookie?.hasPrefix("op_page=") == true, "the key link sets op_page")
    }

    func testTypedCallsDecodeTheRealPage() async throws {
        let ep = try await endpoint()
        let client = PageClient(connection: try await WebSocketConnector(endpoint: ep).connect())
        await client.start()
        defer { Task { await client.close() } }
        let api = OperatorAPI(client: client)

        let nodes = try await api.nodes()
        XCTAssertEqual(nodes.first?.name, "local")
        XCTAssertTrue(nodes.first?.online == true)

        let rows = try await api.ps(node: "local")
        XCTAssertNotNil(rows.first { $0.name == chat.name })
        XCTAssertNotNil(rows.first { $0.name == term.name })

        _ = try await api.asks(node: "local") // decodes; the dev node has none

        var follow = await api.followNodes().makeAsyncIterator()
        let first = try await follow.next()
        XCTAssertEqual(first?.map(\.name), nodes.map(\.name), "nodes{follow} starts with the list")

        var changes = await api.changes(node: "local").makeAsyncIterator()
        let c = try await changes.next()
        XCTAssertNotNil(c, "changes opens with an event")

        do {
            _ = try await client.call("no.such.method", params: .object([:]))
            XCTFail("the page relays no such method")
        } catch let e as WireError {
            XCTAssertFalse(e.code.isEmpty)
        }
    }

    func testStoreSendsAndFollowsTheTranscript() async throws {
        let store = MeshStore(connector: WebSocketConnector(endpoint: try await endpoint()))
        store.start()
        defer { store.stop() }
        try await eventually("live") { store.connection == .live }
        try await eventually("ps of local") { store.row(self.chat) != nil && store.row(self.term) != nil }
        XCTAssertTrue(store.row(term)?.isTerminal == true, "a terminal tool is a terminal")
        XCTAssertFalse(store.row(chat)?.hasTerminal == true)

        store.opened(chat)
        let text = "hello from the app \(UUID().uuidString.prefix(8))"
        let ok = await store.send(chat, text: text)
        XCTAssertTrue(ok, store.lastError ?? "")
        try await eventually("the transcript holds the message") {
            store.transcripts[self.chat]?.contains { $0.kind == "user" && ($0.text ?? "").contains(text) } == true
        }
        try await eventually("the pending copy gives way") { (store.pending[self.chat] ?? []).isEmpty }
        try await eventually("a reply after it, from the changes stream") {
            guard let t = store.transcripts[self.chat], let i = t.lastIndex(where: { $0.kind == "user" && ($0.text ?? "").contains(text) }) else { return false }
            return t[(i + 1)...].contains { $0.kind == "assistant" }
        }
        try await eventually("idle again") { store.row(self.chat)?.state == .idle }
    }

    func testQuestionReachesTheInboxAndIsAnswered() async throws {
        let store = MeshStore(connector: WebSocketConnector(endpoint: try await endpoint()))
        store.start()
        defer { store.stop() }
        try await eventually("live") { store.connection == .live }
        try await eventually("chat idle") { store.row(self.chat)?.state == .idle }

        let ok = await store.send(chat, text: "standin ask Which branch should the app use?")
        XCTAssertTrue(ok, store.lastError ?? "")
        var question: Question?
        try await eventually("the question in the inbox") {
            for item in store.inbox {
                if case .question(let ref, _, let q) = item, ref == self.chat { question = q; return true }
            }
            return false
        }
        XCTAssertEqual(store.row(chat)?.state, .needsYou)
        let answered = await store.acceptRecommendation(chat, question: question!)
        XCTAssertTrue(answered, store.lastError ?? "")
        try await eventually("the inbox empties") {
            !store.inbox.contains { if case .question(let ref, _, _) = $0 { return ref == self.chat }; return false }
        }
    }

    func testTerminalTakesTypesAndResizes() async throws {
        let store = MeshStore(connector: WebSocketConnector(endpoint: try await endpoint()))
        store.start()
        defer { store.stop() }
        try await eventually("ps") { store.row(self.term) != nil }
        guard let ch = await store.terminal(term) else { return XCTFail("no channel") }

        var output = Data()
        var attached = false, inputOn = false, sized: (Int, Int)?
        let events = Task { @MainActor in
            for try await e in ch.events {
                switch e {
                case .output(let d): output.append(d)
                case .attached: attached = true
                case .input(let on): inputOn = on
                case .size(let c, let r): sized = (c, r)
                case .waiting: break
                }
            }
        }
        defer { events.cancel() }
        var text: String { String(decoding: output, as: UTF8.self) }

        try await eventually("attached, with the ring") { attached && text.contains("standin-term ready") }
        await ch.take()
        try await eventually("input on") { inputOn }
        await ch.control(.resize(cols: 100, rows: 30))
        try await eventually("the node's size") { sized.map { $0 == (100, 30) } ?? false }
        try await eventually("the tool sees the size") { text.contains("size=100x30") || text.contains("size=30x100") }
        await ch.send(Data("/keys\r".utf8))
        await ch.send(Data("a\r".utf8)) // the pty is canonical: a line at a time
        try await eventually("the key reached the tool") { text.contains("standin-term key 61") }
        await ch.control(.release)
        try await eventually("input off") { !inputOn }
        await ch.close()
    }

    func testAStaleCredentialIsRefusedAndNotRetried() async throws {
        var ep = try await endpoint()
        ep.cookie = "op_page=not-a-key"
        let conn = try await WebSocketConnector(endpoint: ep).connect()
        do {
            for try await _ in conn.incoming {}
            XCTFail("the page took a bad cookie")
        } catch {
            XCTAssertEqual(error as? ClientError, .unauthorized, "\(error)")
        }

        let store = MeshStore(connector: WebSocketConnector(endpoint: ep))
        store.start()
        defer { store.stop() }
        try await eventually("refused") { store.credentialRefused }
        try await Task.sleep(nanoseconds: 1_500_000_000)
        XCTAssertTrue(store.credentialRefused, "no retry after a refusal")
        if case .lost = store.connection {} else { XCTFail("lost, not \(store.connection)") }
    }

    func testReconnectReadsEverythingAgain() async throws {
        let store = MeshStore(connector: WebSocketConnector(endpoint: try await endpoint()))
        store.start()
        defer { store.stop() }
        try await eventually("live") { store.connection == .live && store.row(self.chat) != nil }
        store.stop()
        XCTAssertEqual(store.connection, .idle)
        store.start()
        try await eventually("live again") { store.connection == .live }
        let ok = await store.send(chat, text: "after the reconnect")
        XCTAssertTrue(ok, store.lastError ?? "")
    }
}

extension RealPageTests {
    func testAChatToolInItsTerminalUIIsAttached() async throws {
        let store = MeshStore(connector: WebSocketConnector(endpoint: try await endpoint()))
        store.start()
        defer { store.stop() }
        try await eventually("ps") { store.row(self.tui) != nil }
        XCTAssertTrue(store.row(tui)?.inTerminalUI == true, "a chat tool started with --terminal is in its terminal UI")
        guard let ch = await store.terminal(tui) else { return XCTFail("no channel") }
        var attached = false, inputOn = false, failed: Error?
        let events = Task { @MainActor in
            do {
                for try await e in ch.events {
                    if case .attached = e { attached = true }
                    if case .input(let on) = e { inputOn = on }
                }
            } catch { failed = error }
        }
        defer { events.cancel() }
        try await eventually("attached as a follower") { attached || failed != nil }
        XCTAssertNil(failed)
        XCTAssertFalse(inputOn, "a follower's keys wait for take")
        await ch.control(.take)
        try await eventually("input on") { inputOn }
        await ch.close()
    }
}

extension RealPageTests {
    func testPagingBackReadsOlderEntries() async throws {
        let store = MeshStore(connector: WebSocketConnector(endpoint: try await endpoint()))
        store.start()
        defer { store.stop() }
        try await eventually("live") { store.connection == .live && store.row(self.chat) != nil }
        for i in 1...3 {
            let ok = await store.send(chat, text: "page \(i)")
            XCTAssertTrue(ok, store.lastError ?? "")
            try await eventually("idle after \(i)") { store.row(self.chat)?.state == .idle }
        }
        // The store reads a 200-entry tail, more than this session holds; page back through the API in twos.
        let client = PageClient(connection: try await WebSocketConnector(endpoint: try await endpoint()).connect())
        await client.start()
        defer { Task { await client.close() } }
        let api = OperatorAPI(client: client)
        let tail = try await api.transcript(chat, limit: 2)
        let first = try XCTUnwrap(tail.entries.first?.n)
        XCTAssertGreaterThan(first, 2)
        let older = try await api.transcript(chat, before: first, limit: 2)
        XCTAssertEqual(older.entries.map(\.n), [first - 2, first - 1])
    }

    func testStartStopAndResumeASession() async throws {
        guard let dir = env["OP_INT_DIR"] else { throw XCTSkip("OP_INT_DIR is unset") }
        let store = MeshStore(connector: WebSocketConnector(endpoint: try await endpoint()))
        store.start()
        defer { store.stop() }
        try await eventually("live") { store.connection == .live }
        let started = await store.startSession(dir: dir, tool: "claude")
        let ref = try XCTUnwrap(started, store.lastError ?? "")
        try await eventually("the new session in ps") { store.row(ref)?.state == .idle }
        let stopped = await store.stopSession(ref)
        XCTAssertTrue(stopped, store.lastError ?? "")
        try await eventually("ended") { store.row(ref)?.state.isLive == false }
        let resumed = await store.resume(ref)
        XCTAssertTrue(resumed, store.lastError ?? "")
        try await eventually("back") { store.row(ref)?.state == .idle }
        _ = await store.stopSession(ref)
    }

    func testImagesAndToolCallsDecode() async throws {
        let store = MeshStore(connector: WebSocketConnector(endpoint: try await endpoint()))
        store.start()
        defer { store.stop() }
        try await eventually("live") { store.connection == .live && store.row(self.media) != nil }
        store.opened(media)
        try await eventually("the transcript, with its tool calls") {
            (store.transcripts[self.media] ?? []).filter { $0.kind == "tool" }.count >= 2
        }
        let entries = store.transcripts[media] ?? []

        let sent = try XCTUnwrap(entries.first { !($0.images ?? []).isEmpty }, "a user entry carries the image")
        XCTAssertEqual(sent.kind, "user")
        let info = try XCTUnwrap(sent.images?.first)
        XCTAssertEqual(info.type, "image/png")
        XCTAssertEqual(info.name, "layout.png")
        let img = try await store.image(media, id: info.id)
        XCTAssertEqual(img.data.count, info.bytes)
        XCTAssertEqual(Array(img.data.prefix(8)), [0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A], "PNG bytes")
        do {
            _ = try await store.image(media, id: "m-999999-1") // well formed, not stored
            XCTFail("an unknown image is refused")
        } catch let e as DetailError {
            if case .notFound = e {} else { XCTFail("unknown image: \(e)") }
        }

        let tools = entries.filter { $0.kind == "tool" }
        XCTAssertEqual(tools.map(\.tool), ["Bash", "Read"])
        let ls = try await store.toolCall(session: media, index: tools[0].n)
        XCTAssertTrue(ls.input.contains("ls -l"), ls.input)
        XCTAssertTrue(ls.output.contains("layout.png"), ls.output)
        XCTAssertFalse(ls.failed)
        XCTAssertFalse(ls.pending)
        let read = try await store.toolCall(session: media, index: tools[1].n)
        XCTAssertTrue(read.input.contains("src/missing.swift"), read.input)
        XCTAssertTrue(read.output.contains("File does not exist"), read.output)
        XCTAssertTrue(read.failed, "is_error marks the call failed")
        do {
            _ = try await store.toolCall(session: media, index: sent.n)
            XCTFail("a user entry is not a tool call")
        } catch let e as DetailError {
            if case .notFound = e {} else { XCTFail("not a call: \(e)") }
        }
    }

    func testCreateAndCloseTopicOnRealPage() async throws {
        let store = MeshStore(connector: WebSocketConnector(endpoint: try await endpoint()))
        store.start()
        defer { store.stop() }
        try await eventually("live") { store.connection == .live && store.sessions["local"] != nil }

        let title = "Int topic \(UUID().uuidString.prefix(6))"
        let created = await store.createTopic(title: title)
        // A dev node without a configured lead tool may refuse topic.new with lead:true; skip only on that setup refusal.
        if created == nil, let err = store.lastError, err.contains("no chief") || err.contains("not configured") || err.contains("no tool") || err.contains("not found") {
            throw XCTSkip("devnode has no lead tool configured for topic.new: \(err)")
        }
        let rec = try XCTUnwrap(created, store.lastError ?? "topic.new failed")
        XCTAssertEqual(rec.status, "open")
        try await eventually("topic appears in groupsByTopic") {
            store.groupsByTopic().contains { $0.id == rec.id }
        }
        let group = try XCTUnwrap(store.groupsByTopic().first { $0.id == rec.id })
        XCTAssertEqual(group.title, title)
        if let lead = rec.lead, !lead.isEmpty {
            XCTAssertFalse(
                store.groupsByTopic().first { $0.id.isEmpty }?.sessions.contains { $0.ref.name == lead } == true,
                "lead must be grouped under its topic, not No topic"
            )
        }

        let closed = await store.closeTopic(id: rec.id)
        XCTAssertTrue(closed, store.lastError ?? "topic.done failed")
        try await eventually("topic marked done on real node") {
            store.topics.first { $0.id == rec.id }?.status == "done"
        }
    }
}
