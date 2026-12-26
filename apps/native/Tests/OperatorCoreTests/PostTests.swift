import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class PostTests: XCTestCase {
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

    private func ago(_ s: TimeInterval) -> String { WireTime.format(Date().addingTimeInterval(-s)) }

    private func sent(_ page: MockPage, _ method: String) async -> JSONValue? {
        for text in await page.received.reversed() {
            let v = try? JSONDecoder.op.decode(JSONValue.self, from: Data(text.utf8))
            if v?["method"]?.stringValue == method { return v?["params"] }
        }
        return nil
    }

    private static let png = Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D])
    private static let jpeg = Data([0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10])

    private func count(_ v: JSONValue?) -> Int {
        if case .array(let a)? = v { return a.count }
        return 0
    }

    func testMarkdownBlocks() {
        let tags = "> ~~~\n> </details>\n> #7\n> ~~~\n\n~~~\n</details>\n~~~\n\nEnd" // closing tags that are code
        let cases: [(String, [MarkdownBlock])] = [
            ("<details><summary>Build log</summary>\n\nall green\n</details>", [.details(summary: "Build log", open: false, body: "all green")]),
            ("<details open><summary>Build log</summary>all green</details>", [.details(summary: "Build log", open: true, body: "all green")]),
            ("<details>all green</details>", [.details(summary: "Details", open: false, body: "all green")]),
            ("Intro\n<details><summary>A</summary>one</details>\nMiddle\n<details><summary>B</summary>two</details>\nOutro",
             [.text("Intro"), .details(summary: "A", open: false, body: "one"), .text("Middle"),
              .details(summary: "B", open: false, body: "two"), .text("Outro")]),
            ("Intro <details><summary>A</summary>one", [.text("Intro <details><summary>A</summary>one")]),
            ("Sizes:\n| Folder | Size | Use |\n|:--|--:|:-:|\n| `a\\|b` | 4 GB |\nmore\n\nDone",
             [.text("Sizes:"), .table(align: [.leading, .trailing, .center], rows: [["Folder", "Size", "Use"], ["`a|b`", "4 GB"], ["more"]]), .text("Done")]),
            ("a | b\n--- | ---", [.table(align: [.leading, .leading], rows: [["a", "b"]])]),
            ("## Plan\n#7 first\n- **one**\n  wrapped\n  - two\n3) three\n\n* * *\n> quoted\n>- in it",
             [.heading(level: 2, text: "Plan"), .text("#7 first"), .item(depth: 0, marker: "•", text: "**one**\nwrapped"),
              .item(depth: 1, marker: "•", text: "two"), .item(depth: 0, marker: "3.", text: "three"), .rule, .quote("quoted\n- in it")]),
            ("```html\n<details>\n\n# a\n</details>\n```\nafter\n~~~\n- cut", [.code("<details>\n\n# a\n</details>"), .text("after"), .code("- cut")]),
            ("> 0 | Count\n---|---\ntrue | 1\n- | Value\n--|--\nx|y",
             [.table(align: [.leading, .leading], rows: [["> 0", "Count"], ["true", "1"]]), .table(align: [.leading, .leading], rows: [["-", "Value"], ["x", "y"]])]),
            ("a \\| b\n---\nnext", [.text("a \\| b"), .rule, .text("next")]),
            ("> ~~~\n> <details>x</details>\n> #7\n> ~~~", [.quote("~~~\n<details>x</details>\n#7\n~~~")]),
            ("<details open>\n\(tags)\n</details>", [.details(summary: "Details", open: true, body: tags)]),
            // a table still arriving, and text that only looks like a block
            ("a | b", [.text("a | b")]),
            ("| a | b |\n|---|", [.text("| a | b |\n|---|")]),
            ("one\n  two\n\n**three** -4 1.5", [.text("one\n  two\n\n**three** -4 1.5")]),
        ]
        for (text, want) in cases { XCTAssertEqual(MarkdownBlock.parse(text), want, text) }
        let block = "<details><summary>Log</summary>\n\nall green\n</details>"
        XCTAssertEqual(MeshStore.paragraphs("Intro\n\n\(block)\n\nOutro"), ["Intro", block, "Outro"])
        XCTAssertEqual(MeshStore.paragraphs("~~~\n<details>\n~~~\n\nAfter\n\n\(block)"), ["~~~\n<details>\n~~~", "After", block])
        XCTAssertEqual(MeshStore.paragraphs("<details open>\n\(tags)\n</details>"), ["<details open>\n\(tags)\n</details>"])
    }

    func testComposeOrderActivityAndReply() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.addTopic(TopicRecord(id: "a1", title: "Older", createdAt: ago(300)), post: "Older post", from: "operator")
        await page.addTopic(TopicRecord(id: "b2", title: "Bumped", createdAt: ago(200), bumpedAt: ago(10)), post: "Bumped post", from: "operator")
        await page.addTopic(TopicRecord(id: "c3", title: "Newest", createdAt: ago(100)), post: "Newest post", from: "operator")
        await page.logMessage(topic: "a1", from: "operator", text: "owner says", at: Date().addingTimeInterval(-50))
        await page.logMessage(topic: "c3", from: "local/helper", text: "helper says", at: Date().addingTimeInterval(-20))
        let store = try await live(page)
        defer { store.stop() }
        try await until { store.topics.count == 3 }

        // Newest bumped_at ?? created_at first.
        XCTAssertEqual(store.posts().map(\.id), ["b2", "c3", "a1"])

        // Activity merges message rows across posts, newest first, with author labels.
        await store.loadTopicLogs()
        let rows = store.activity()
        XCTAssertEqual(rows.map(\.line.text), ["helper says", "owner says", "Newest post", "Bumped post", "Older post"])
        XCTAssertEqual(rows.first?.author, "local/helper")
        XCTAssertEqual(rows.first(where: { $0.line.text == "owner says" })?.author, "you")

        // Compose: first line is the title, the whole text is the lead's first message.
        let made = await store.createPost(text: "Ship the login form\nwith a spinner")
        let rec = try XCTUnwrap(made)
        XCTAssertEqual(rec.title, "Ship the login form")
        let briefEntry = await page.transcript(SessionRef(node: "local", name: try XCTUnwrap(rec.lead))).first
        XCTAssertEqual(briefEntry?.text, "Ship the login form\nwith a spinner")
        let lead = try XCTUnwrap(rec.lead)
        let leadRef = SessionRef(node: "local", name: lead)
        let create = await sent(page, "topic.new")
        XCTAssertEqual(create?["lead"]?.boolValue, true)
        XCTAssertEqual(create?["brief"]?.stringValue, "Ship the login form\nwith a spinner")
        // The italic copy of the post gives way to the lead's transcript: the text shows once.
        await store.loadTranscript(leadRef)
        XCTAssertEqual(store.transcripts[leadRef]?.filter { $0.text == "Ship the login form\nwith a spinner" }.count, 1)
        XCTAssertEqual(store.pending[leadRef] ?? [], [])

        // A reply on a lead's thread goes through chief + the topic the store resolves for the lead.
        try await until { store.leadTopic(leadRef) != nil }
        let topic = try XCTUnwrap(store.leadTopic(leadRef))
        XCTAssertEqual(topic, rec.id)
        let ok = await store.send(leadRef, text: "go ahead", topic: topic)
        XCTAssertTrue(ok)
        let frame = await sent(page, "send")
        XCTAssertEqual(frame?["name"]?.stringValue, "chief")
        XCTAssertEqual(frame?["topic"]?.stringValue, rec.id)
        XCTAssertEqual(frame?["text"]?.stringValue, "go ahead")
        let end = Date().addingTimeInterval(3)
        while !(await page.transcript(leadRef)).contains(where: { $0.text == "go ahead" }) {
            if Date() > end { XCTFail("the lead never got the reply"); break }
            try await Task.sleep(nanoseconds: 10_000_000)
        }

        // A reply to a lead-less post wakes a new lead that carries the post, then the reply.
        let woken = await store.replyToPost("a1", text: "please continue")
        let ref = try XCTUnwrap(woken)
        let texts = await page.transcript(ref).compactMap(\.text)
        XCTAssertEqual(Array(texts.prefix(2)), ["Older post", "please continue"])

        // Pasted images ride the chief send: text + image, then image-only; stored bytes are cached under the lead.
        let withText = await store.createPost(text: "Look at this", images: [ImageAttachment(name: "a.png", data: Self.png)])
        let textRec = try XCTUnwrap(withText)
        let textLead = SessionRef(node: "local", name: try XCTUnwrap(textRec.lead))
        let textEntries = await page.transcript(textLead)
        let textImage = try XCTUnwrap(textEntries.last?.images?.first)
        XCTAssertEqual(store.imageCache.get(DetailKey(ref: textLead, id: textImage.id))?.data, Self.png)

        let imageOnly = await store.createPost(text: "", images: [ImageAttachment(name: "shot.png", data: Self.png)])
        let onlyRec = try XCTUnwrap(imageOnly)
        let onlyLead = SessionRef(node: "local", name: try XCTUnwrap(onlyRec.lead))
        let onlyEntries = await page.transcript(onlyLead)
        XCTAssertEqual(onlyEntries.last?.images?.count, 1)

        // A reply with an image to a lead-less post forwards it and caches the stored bytes.
        let replied = await store.replyToPost("b2", text: "see this", images: [ImageAttachment(name: "r.jpg", data: Self.jpeg)])
        let imgReply = try XCTUnwrap(replied)
        let replyEntries = await page.transcript(imgReply)
        let replyImage = try XCTUnwrap(replyEntries.last?.images?.first)
        XCTAssertEqual(store.imageCache.get(DetailKey(ref: imgReply, id: replyImage.id))?.data, Self.jpeg)
    }

    func testParticipants() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        var rec = TopicRecord(id: "t1", title: "Login fix", lead: "lead", createdAt: ago(300))
        rec.participants = [TopicParticipant(session: "local/dev")]
        await page.addTopic(rec, post: "Fix the login form", from: "operator")
        var leadRow = SessionRow(name: "lead", state: .idle, tool: "claude")
        leadRow.leadOf = "t1"
        await page.add(leadRow)
        var dev = SessionRow(name: "dev", state: .idle, tool: "claude", topic: "t1")
        dev.agent = "Dev"
        let turn = [
            TranscriptEntry(n: 1, kind: "user", text: "earlier"), TranscriptEntry(n: 2, kind: "user", text: "check the form"),
            TranscriptEntry(n: 3, kind: "assistant", text: "all green"),
        ]
        await page.add(dev, entries: turn)
        // The PM's own rows and owner-to-PM rows are in its transcript already; only the worker's exchange is a participant row.
        await page.logMessage(topic: "t1", from: "local/lead", fromSession: "local/lead", toSession: "operator", text: "on it", at: Date().addingTimeInterval(-40))
        await page.logMessage(topic: "t1", from: "operator", toSession: "local/lead", text: "thanks", at: Date().addingTimeInterval(-30))
        await page.logMessage(topic: "t1", from: "operator", toSession: "local/dev", text: "@dev check the form", at: Date().addingTimeInterval(-20))
        await page.logMessage(topic: "t1", from: "local/dev", fromSession: "local/dev", toSession: "operator", text: "all green\nsecond line",
                              entries: TopicEntries(first: 2, last: 3), at: Date().addingTimeInterval(-10))
        let store = try await live(page)
        defer { store.stop() }
        try await until { store.topics.count == 1 && store.participantLabel("local/dev") == "Dev" }
        await store.loadTopicLogs()

        XCTAssertEqual(store.participantRows(topic: "t1").map(\.text), ["@dev check the form", "all green\nsecond line"])
        let devRef = SessionRef(node: "local", name: "dev")
        XCTAssertEqual(store.route("@dev check the form", topic: "t1"), devRef)
        let ok = await store.sendToWorker(devRef, text: "@dev check the form")
        XCTAssertTrue(ok)
        let frame = await sent(page, "send")
        XCTAssertEqual(frame?["name"]?.stringValue, "dev")
        XCTAssertEqual(frame?["text"]?.stringValue, "@dev check the form")
        let shot = await store.sendToWorker(devRef, text: "@dev see", images: [ImageAttachment(name: "a.png", data: Self.png)])
        XCTAssertTrue(shot)
        let withImage = await sent(page, "send")
        XCTAssertEqual(withImage?["name"]?.stringValue, "dev")
        XCTAssertEqual(count(withImage?["images"]), 1)
        let reply = try XCTUnwrap(store.participantRows(topic: "t1").last)
        let work = await store.turnEntries(reply)
        XCTAssertEqual(work.map(\.n), [2, 3])
        let read = await sent(page, "transcript")
        XCTAssertEqual(read?["before"]?.intValue, 4)
        XCTAssertEqual(read?["limit"]?.intValue, 2)
        XCTAssertEqual(store.postPreview(try XCTUnwrap(store.topics.first)), "Dev: all green")
    }

    /// Each sender's initial comes from its own name or agent; only the owner is `you`, only a lead or a chief is `Chief`.
    func testThreadSenders() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local"), NodeInfo(name: "box", kind: "node", online: true)])
        var rec = TopicRecord(id: "t1", title: "Login fix", lead: "lead", createdAt: ago(300))
        rec.participants = [TopicParticipant(session: "box/gone-1"), TopicParticipant(session: "box/gone-2", agent: "tester")]
        await page.addTopic(rec, post: "Fix it", from: "operator")
        await page.addTopic(TopicRecord(id: "t2", title: "Briefing", createdAt: ago(200)), post: "Good morning", from: "local/chief")
        await page.add(SessionRow(name: "lead", state: .idle, role: "operator"))
        await page.add(SessionRow(name: "pm", state: .idle, role: "operator", leadOf: "t9"))
        await page.add(SessionRow(name: "chief", state: .idle, role: "chief"))
        for (name, agent) in [("w1", "planner"), ("w2", "ios-designer"), ("w3", "@dev"), ("w4", "🤖"), ("lead", "reviewer")] {
            var row = SessionRow(name: name, state: .idle)
            row.agent = agent
            await page.add(row, node: "box")
        }
        await page.add(SessionRow(name: "helper", state: .idle), node: "box")
        let store = try await live(page)
        defer { store.stop() }
        try await until { store.topics.count == 2 && store.sessions["box"]?.count == 6 }

        let cases: [(from: String?, role: String?, kind: ThreadSender.Kind, label: String, initial: String)] = [
            ("operator", "operator", .owner, "you", "O"), ("local/operator", "operator", .owner, "you", "O"),
            ("box/operator", nil, .owner, "you", "O"),
            ("op", "monitor", .notice, "Notice", "N"), ("terminal", "unverified", .terminal, "Terminal", "T"),
            ("local/lead", "operator", .chief, "Chief", "C"), ("pm", "operator", .chief, "Chief", "C"),
            ("local/chief", "chief", .chief, "Chief", "C"),
            ("box/w1", nil, .agent, "planner", "P"), ("box/w2", nil, .agent, "ios-designer", "I"),
            ("box/w3", nil, .agent, "@dev", "D"), ("box/w4", nil, .agent, "🤖", "W"),
            ("box/lead", nil, .agent, "reviewer", "R"), // another node's session with the lead's name
            ("box/helper", nil, .agent, "helper", "H"), ("box/gone-1", nil, .agent, "gone-1", "G"),
            ("box/gone-2", nil, .agent, "tester", "T"), // no longer in ps: the agent its topic recorded
            // An external device's own name is never the owner, a mark of the node or a session.
            ("operator", "external", .agent, "operator", "O"), ("op", "external", .agent, "op", "O"),
            ("terminal", "external", .agent, "terminal", "T"), ("lead", "external", .agent, "lead", "L"),
            ("op", nil, .notice, "Notice", "N"), ("terminal", nil, .terminal, "Terminal", "T"),
            ("local/op", nil, .agent, "op", "O"), ("local/terminal", nil, .agent, "terminal", "T"),
            ("local/gone-chief", "chief", .chief, "Chief", "C"), // no longer in ps
            ("box/-🚀", nil, .unknown, "Unknown", "?"), (nil, nil, .unknown, "Unknown", "?"),
        ]
        for c in cases {
            let s = store.threadSender(TranscriptEntry(n: 1, kind: "user", text: "hi", from: c.from, role: c.role), topic: "t1")
            XCTAssertEqual(s.kind, c.kind, "\(c)")
            XCTAssertEqual(s.label, c.label, "\(c)")
            XCTAssertEqual(s.initial, c.initial, "\(c)")
        }
        XCTAssertEqual(store.threadSender(TranscriptEntry(n: 2, kind: "assistant", text: "on it"), topic: "t1"), .chief)
        // A log row that names nobody is the owner's; otherwise its session decides.
        for from in [nil, "operator", "local/operator"] {
            XCTAssertEqual(store.threadSender(TopicLogLine(n: 1, from: from, text: "hi"), topic: "t1"), .owner, "\(from ?? "nil")")
        }
        XCTAssertEqual(store.threadSender(TopicLogLine(n: 1, from: "box/x", fromSession: "box/w1", text: "hi"), topic: "t1").initial, "P")
        // A session named like a mark of the node keeps its node, also when `from_session` is bare.
        for (from, session, initial) in [("local/op", "op", "O"), ("local/op", "local/op", "O"), ("local/terminal", "terminal", "T")] {
            let s = store.threadSender(TopicLogLine(n: 1, from: from, fromSession: session, text: "hi"), topic: "t1")
            XCTAssertEqual(s.kind, .agent, "\(from) \(session)")
            XCTAssertEqual(s.label, String(from.dropFirst("local/".count)), "\(from) \(session)")
            XCTAssertEqual(s.initial, initial, "\(from) \(session)")
        }
        // A post's sender is unknown until its log is read.
        XCTAssertNil(store.postSender("t2"))
        await store.loadTopicLogs()
        XCTAssertEqual(store.postSender("t2"), .chief)
        XCTAssertEqual(store.postSender("t1"), .owner)
    }
}
