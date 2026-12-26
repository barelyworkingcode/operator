import Foundation
import XCTest
@testable import OperatorCore

final class VoiceModeTests: XCTestCase {
    func testTurnFlow() {
        var t = VoiceTurn()
        _ = t.apply(.listen)
        XCTAssertEqual(t.presence, .listening)

        _ = t.apply(.heard("what's on today", at: 10))
        XCTAssertEqual(t.apply(.tick(at: 12.4)), [])
        let sent = t.apply(.tick(at: 12.6))
        XCTAssertTrue(sent.contains(.send("what's on today")))
        XCTAssertTrue(sent.contains(.earcon(.send)))
        // A soft sound every 3 s while the reply is worked on, and none while it is spoken.
        XCTAssertEqual(t.apply(.tick(at: 15.5)), [])
        XCTAssertEqual(t.apply(.tick(at: 15.6)), [.earcon(.working)])
        XCTAssertEqual(t.apply(.tick(at: 18.6)), [.earcon(.working)])

        _ = t.apply(.row(SessionRow(name: "a-1", state: .busy)))
        XCTAssertEqual(t.presence, .thinking)
        XCTAssertTrue(t.apply(.reply("It is **sunny** `now`", done: true)).contains(.speak("It is sunny now")))
        XCTAssertEqual(t.presence, .speaking)

        XCTAssertEqual(t.apply(.tick(at: 21.7)), [])
        XCTAssertEqual(t.apply(.heard("wait stop", at: 21.8)), [.stopSpeaking])

        // A sentence that trails off waits longer.
        _ = t.apply(.heard("Check the build and", at: 22))
        XCTAssertEqual(t.apply(.tick(at: 26.9)), [])
        XCTAssertTrue(t.apply(.tick(at: 27.1)).contains(.send("Check the build and")))
        // The interrupt above does not silence the sound for what is said after it.
        XCTAssertEqual(t.apply(.tick(at: 30.1)), [.earcon(.working)])
        _ = t.apply(.reply("", done: true))

        // Noise alone is never sent; a real short word is.
        for noise in [".", "mmm", "um, uh"] {
            _ = t.apply(.heard(noise, at: 28))
            XCTAssertEqual(t.apply(.tick(at: 34)), [], noise)
        }
        _ = t.apply(.heard("stop", at: 35))
        XCTAssertTrue(t.apply(.tick(at: 37.6)).contains(.send("stop")))

        _ = t.apply(.heard("hello", at: 38))
        XCTAssertTrue(t.apply(.toggle).contains(.send("hello")))

        let ask = SessionRow(name: "a-1", state: .needsYou, questions: [Question(id: "q1", question: "Delete it?")])
        let spoke = t.apply(.row(ask))
        _ = t.apply(.reply("", done: true))
        XCTAssertEqual(t.presence, .confirm)
        XCTAssertTrue(spoke.contains(.speak("Delete it? Say \"send it\" or \"cancel\".")))
        _ = t.apply(.heard("go ahead", at: 40))
        XCTAssertTrue(t.apply(.tick(at: 42.6)).contains(.answer(id: "q1", text: "Yes, go ahead.")))
        _ = t.apply(.row(SessionRow(name: "a-1", state: .busy)))
        _ = t.apply(.reply("", done: false))
        XCTAssertEqual(t.apply(.tick(at: 45.6)), [.earcon(.working)])

        _ = t.apply(.row(SessionRow(name: "a-1", state: .idle)))
        _ = t.apply(.listen)
        _ = t.apply(.heard("new topic", at: 50))
        XCTAssertTrue(t.apply(.tick(at: 52.6)).contains(.newTopic))

        _ = t.apply(.connection(live: false))
        XCTAssertEqual(t.presence, .asleep)
        XCTAssertTrue(t.apply(.connection(live: true)).contains(.earcon(.reconnect)))

        // Claude speaks during the turn, each sentence once.
        _ = t.apply(.row(SessionRow(name: "a-1", state: .busy, tool: "claude")))
        _ = t.apply(.reply("", done: false))
        XCTAssertEqual(t.apply(.reply("One. ", done: false)), [.speak("One.")])
        XCTAssertEqual(t.apply(.reply("One. Two. ", done: false)), [])
        XCTAssertEqual(t.apply(.spoken), [.speak("Two.")])
        XCTAssertEqual(t.apply(.spoken), [])
        XCTAssertEqual(t.apply(.reply("One. Two. Three.", done: true)), [.speak("Three.")])
        _ = t.apply(.spoken)

        // An interrupt silences the rest of that reply only.
        _ = t.apply(.reply("", done: false))
        XCTAssertEqual(t.apply(.reply("Four. ", done: false)), [.speak("Four.")])
        XCTAssertEqual(t.apply(.toggle), [.stopSpeaking])
        XCTAssertEqual(t.apply(.reply("Four. Five. ", done: false)), [])
        XCTAssertEqual(t.apply(.reply("Four. Five. Six.", done: true)), [])
        _ = t.apply(.reply("", done: false))
        XCTAssertEqual(t.apply(.reply("Seven. ", done: false)), [.speak("Seven.")])
        _ = t.apply(.spoken)

        _ = t.apply(.row(SessionRow(name: "a-1", state: .busy, tool: "codex")))
        _ = t.apply(.reply("", done: false))
        XCTAssertEqual(t.apply(.reply("One.", done: false)), [])
        XCTAssertEqual(t.apply(.reply("One.", done: true)), [.speak("One.")])
        _ = t.apply(.spoken)

        // "Hang up" alone ends Voice Mode after a goodbye; inside a sentence it is sent.
        _ = t.apply(.heard("Hang up the coat", at: 60))
        XCTAssertTrue(t.apply(.tick(at: 62.6)).contains(.send("Hang up the coat")))
        // A tap during the goodbye stays, and the answer still to come is spoken.
        _ = t.apply(.row(SessionRow(name: "a-1", state: .busy, tool: "claude")))
        _ = t.apply(.reply("", done: false))
        _ = t.apply(.heard("End call.", at: 65))
        XCTAssertEqual(t.apply(.tick(at: 67.6)), [.closeMic, .speak("Goodbye.")])
        XCTAssertTrue(t.apply(.toggle).contains(.openMic))
        XCTAssertEqual(t.apply(.reply("Two. ", done: false)), [.speak("Two.")])
        _ = t.apply(.spoken)
        _ = t.apply(.heard("Hang up.", at: 70))
        XCTAssertEqual(t.apply(.tick(at: 72.6)), [.closeMic, .speak("Goodbye.")])
        XCTAssertTrue(t.apply(.spoken).contains(.ended))
    }

    func testDisconnectHoldAndExplicitSend() {
        var t = VoiceTurn()
        let a1 = SessionRef(node: "local", name: "a-1")
        let a2 = SessionRef(node: "local", name: "a-2")
        _ = t.apply(.connection(live: true, session: a1))
        _ = t.apply(.listen)

        // Noise is not held, so hands-free sending goes on after the reconnect.
        _ = t.apply(.heard("um", at: 1))
        _ = t.apply(.connection(live: false))
        _ = t.apply(.heard("um, uh", at: 2))
        XCTAssertNil(t.held)
        _ = t.apply(.connection(live: true, session: a1))
        _ = t.apply(.heard("check mail", at: 3))
        XCTAssertTrue(t.apply(.tick(at: 6)).contains(.send("check mail")))
        _ = t.apply(.delivered)

        _ = t.apply(.heard("walk the dog", at: 10))
        _ = t.apply(.connection(live: false))
        XCTAssertEqual(t.apply(.tick(at: 13)), [])
        XCTAssertEqual(t.apply(.toggle), [])
        XCTAssertEqual(t.held, "walk the dog")
        XCTAssertFalse(t.canSendHeld)

        XCTAssertFalse(t.apply(.connection(live: true, session: a1)).contains(.send("walk the dog")))
        XCTAssertEqual(t.apply(.tick(at: 15)), [])
        XCTAssertTrue(t.canSendHeld)

        XCTAssertEqual(t.apply(.sendHeld), [.send("walk the dog"), .earcon(.send)])
        XCTAssertNil(t.held)
        XCTAssertEqual(t.apply(.sendHeld), [])
        _ = t.apply(.delivered)

        _ = t.apply(.connection(live: false))
        XCTAssertNil(t.uncertainDelivery)
        _ = t.apply(.heard("hello there", at: 20))
        XCTAssertEqual(t.held, "hello there")
        XCTAssertEqual(t.apply(.connection(live: true, session: a2)), [.earcon(.reconnect)])
        XCTAssertNil(t.held)
        XCTAssertFalse(t.canSendHeld)

        _ = t.apply(.heard("check mail", at: 30))
        XCTAssertTrue(t.apply(.tick(at: 32.6)).contains(.send("check mail")))
        _ = t.apply(.connection(live: false))
        XCTAssertEqual(t.uncertainDelivery, "check mail")
        XCTAssertNil(t.held)
        XCTAssertEqual(t.apply(.connection(live: true, session: a2)), [.earcon(.reconnect)])
    }

    func testDeviceRequestTurn() {
        var t = VoiceTurn()
        _ = t.apply(.listen)
        _ = t.apply(.heard("what's on today", at: 10))
        _ = t.apply(.tick(at: 12.6))

        let ask = "Let me check.\n```op-device\n{\"id\":\"r1\",\"op\":\"calendar.events\",\"from\":\"2026-12-14T00:00:00-05:00\",\"to\":\"2026-12-15T00:00:00-05:00\"}\n```"
        _ = t.apply(.row(SessionRow(name: "a-1", state: .busy, tool: "claude")))
        XCTAssertEqual(t.apply(.reply(ask, done: false)), [.speak("Let me check.")])
        XCTAssertEqual(t.apply(.spoken), [])
        let run = t.apply(.reply(ask, done: true))
        guard case .device(let requests)? = run.first, run.count == 1 else { return XCTFail("\(run)") }
        XCTAssertEqual(requests.map(\.id), ["r1"])
        XCTAssertEqual(requests.first?.op, "calendar.events")
        XCTAssertEqual(requests.first?.args["from"], JSONValue.string("2026-12-14T00:00:00-05:00"))
        XCTAssertEqual(t.presence, .tools)

        let sent = t.apply(.device([DeviceResult(id: "r1", ok: true, result: .array([]))]))
        guard case .sendResults(let text)? = sent.first, sent.count == 1 else { return XCTFail("\(sent)") }
        XCTAssertTrue(text.hasPrefix("```op-device-result\n"), text)
        XCTAssertTrue(text.contains("\"id\":\"r1\""), text)
        XCTAssertEqual(t.presence, .thinking)

        _ = t.apply(.reply("", done: false))
        XCTAssertTrue(t.apply(.reply("You are free.", done: true)).contains(.speak("You are free.")))

        XCTAssertEqual(DeviceProtocol.requests(in: "```op-device\nnot json\n```"), [DeviceRequest(id: "", op: "", args: [:])])
    }

    func testSpokenText() {
        XCTAssertEqual(VoiceTurn.spoken("Hello *world*, run `ls` and _go_. Item #1"), "Hello world, run ls and go. Item 1")
        let note = "I've put the details on screen."
        XCTAssertEqual(VoiceTurn.spoken("Here you go. See https://example.com/a for more. Bye."), "Here you go. \(note) Bye.")
        let many = VoiceTurn.spoken("See https://a.example now. Also https://b.example too.")
        XCTAssertEqual(many.components(separatedBy: note).count - 1, 1)
        for raw in ["Look:\n```\nlet x = 1\n```\nDone.", "Table:\n| a | b |\n| 1 | 2 |\nDone."] {
            let out = VoiceTurn.spoken(raw)
            XCTAssertTrue(out.contains(note), out)
            XCTAssertFalse(out.contains("let x") || out.contains("|"), out)
        }
    }

    func testVoiceSessionOnMockPage() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.addProject(ProjectInfo(name: "assistant", dir: "/src/assistant", tool: "claude"))
        await page.addProject(ProjectInfo(name: "inbox", dir: "/src/inbox", tool: "claude"))
        var live = SessionRow(name: "assistant-1", state: .idle, tool: "claude")
        live.project = "assistant"
        await page.add(live)
        let conn = try await MockConnector(page: page).connect()
        let client = PageClient(connection: conn)
        await client.start()
        let api = OperatorAPI(client: client)

        let none = try await VoiceSession(api: api, override: nil).target()
        XCTAssertNil(none)
        let fallback = try await VoiceSession(api: api, override: nil).resolve()
        XCTAssertEqual(fallback, SessionRef(node: "local", name: "chief"), "no project chosen or advertised: Voice Mode talks to chief")
        let chosen = try await VoiceSession(api: api, override: "inbox").target()
        XCTAssertEqual(chosen, "inbox")

        let session = VoiceSession(api: api, override: nil)
        let reused = try await session.open("assistant")
        XCTAssertEqual(reused, SessionRef(node: "local", name: "assistant-1"))
        var frames = await page.received
        XCTAssertFalse(frames.contains { $0.contains("\"start\"") })

        let fresh = try await session.open("inbox")
        XCTAssertEqual(fresh, SessionRef(node: "local", name: "inbox-1"))
        frames = await page.received
        XCTAssertTrue(frames.contains { $0.contains("\"start\"") && $0.contains("\"project\":\"inbox\"") })

        // The live chief has another name: following the alias reads its row, then its new reply.
        let boss = SessionRef(node: "local", name: "boss")
        await page.add(SessionRow(name: boss.name, state: .idle, tool: "claude", role: "chief"))
        var inputs = await session.follow(fallback).makeAsyncIterator()
        guard case .row(let row)? = try await inputs.next() else { return XCTFail("no row") }
        XCTAssertEqual(row.name, boss.name)
        let limit = Task { try await Task.sleep(nanoseconds: 5_000_000_000); await client.close() }
        // The reply lands after the read at the stream's sync, so only the transcript change can bring it.
        while await page.received.filter({ $0.contains("\"transcript\"") }).count < 2, await !client.isClosed {
            try await Task.sleep(nanoseconds: 1_000_000)
        }
        await page.appendEntry(boss, TranscriptEntry(n: 1, kind: "assistant", text: "All green."))
        let reply = VoiceTurn.Input.reply("All green.", done: true)
        var last: VoiceTurn.Input?
        while last != reply, let input = try await inputs.next() { last = input }
        XCTAssertEqual(last, reply)

        await page.add(SessionRow(name: boss.name, state: .busy, tool: "claude", role: "chief"))
        await page.setStreaming("On it. Looking at the")
        await page.appendEntry(boss, TranscriptEntry(n: 1, kind: "user", text: "Check it."))
        let early = VoiceTurn.Input.reply("On it. ", done: false)
        while last != early, let input = try await inputs.next() { last = input }
        XCTAssertEqual(last, early)
        limit.cancel()
    }
}
