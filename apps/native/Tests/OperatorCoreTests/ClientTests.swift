import Foundation
import XCTest
@testable import OperatorCore

final class ClientTests: XCTestCase {
    func client(_ page: MockPage) async throws -> OperatorAPI {
        let conn = try await MockConnector(page: page).connect()
        let c = PageClient(connection: conn)
        await c.start()
        return OperatorAPI(client: c)
    }

    func testPSAndTranscriptAcrossNodes() async throws {
        let api = try await client(await MockPage.demo())
        let local = try await api.ps(node: "local")
        XCTAssertTrue(local.contains { $0.name == "chief" })
        let box = try await api.ps(node: "op-box1")
        XCTAssertEqual(Set(box.map(\.name)), ["w1", "dev", "shell-1"])
        let t = try await api.transcript(SessionRef(node: "op-box1", name: "w1"), after: 2)
        XCTAssertEqual(t.entries.map(\.n), [3, 4])
        XCTAssertEqual(t.total, 4)
    }

    func testErrorsCarryCodeAndHint() async throws {
        let api = try await client(await MockPage.demo())
        do {
            _ = try await api.ps(node: "op-win")
            XCTFail("an offline node answered")
        } catch let e as WireError {
            XCTAssertEqual(e.code, "failed")
        }
        do {
            _ = try await api.client.call("goal.add")
            XCTFail("the page relayed goal.add")
        } catch let e as WireError {
            XCTAssertEqual(e.code, "forbidden")
        }
    }

    func testAnswerClearsTheQuestion() async throws {
        let page = await MockPage.demo()
        let api = try await client(page)
        let ref = SessionRef(node: "local", name: "pm-login")
        let row = try await api.ps(node: "local").first { $0.name == "pm-login" }
        let q = try XCTUnwrap(row?.latestQuestion)
        try await api.answer(ref, question: q.id, text: OperatorAPI.recommendationText)
        let after = await page.row(ref)
        XCTAssertEqual(after?.pendingQuestions, 0)
        XCTAssertEqual(after?.state, .busy)
        let entries = await page.transcript(ref)
        XCTAssertEqual(entries.last?.text, "Go with your recommendation.")
    }

    func testChangesStreamSyncsThenReports() async throws {
        let page = await MockPage.demo()
        let api = try await client(page)
        var it = await api.changes(node: "local").makeAsyncIterator()
        let first = try await it.next()
        XCTAssertEqual(first, .sync)
        await page.reply(SessionRef(node: "local", name: "notes"), text: "Done.")
        let a = try await it.next(), b = try await it.next()
        XCTAssertEqual([a, b], [.transcript(session: "notes"), .status(session: "notes")])
    }

    func testTerminalTakeTypeResizeDetach() async throws {
        let page = await MockPage.demo()
        let api = try await client(page)
        let term = await api.terminal(SessionRef(node: "op-box1", name: "shell-1"))
        var it = term.events.makeAsyncIterator()

        guard case .output(let ring)? = try await it.next() else { return XCTFail("no ring") }
        XCTAssertTrue(String(decoding: ring, as: UTF8.self).contains("mock shell"))
        let attached = try await it.next()
        XCTAssertEqual(attached, .attached(cols: 80, rows: 24))

        await term.send(Data("x".utf8)) // input is off until take: dropped
        await term.control(.take)
        let input = try await it.next()
        XCTAssertEqual(input, .input(true))
        await term.send(Data("ls\r".utf8))
        guard case .output(let echo)? = try await it.next() else { return XCTFail("no echo") }
        XCTAssertTrue(String(decoding: echo, as: UTF8.self).hasPrefix("ls\r\n"))

        await term.control(.resize(cols: 52, rows: 30))
        let size = try await it.next()
        XCTAssertEqual(size, .size(cols: 52, rows: 30))

        await term.close()
        let end = try await it.next()
        XCTAssertNil(end)
    }

    func testDroppedConnectionFailsOpenCalls() async throws {
        let page = await MockPage.demo()
        let conn = try await MockConnector(page: page).connect() as! MockConnection
        let c = PageClient(connection: conn)
        await c.start()
        let s = await c.stream("changes", params: .object([:]))
        var it = s.items.makeAsyncIterator()
        _ = try await it.next() // sync
        conn.drop()
        do {
            _ = try await it.next()
            XCTFail("the stream outlived the socket")
        } catch {
            XCTAssertEqual(error as? ClientError, .connectionLost)
        }
        do {
            _ = try await c.call("ps")
            XCTFail("a call on a closed client answered")
        } catch {
            XCTAssertEqual(error as? ClientError, .notConnected)
        }
    }
}
