import Foundation
import XCTest
@testable import OperatorCore

final class WireTests: XCTestCase {
    func testRequestFrame() throws {
        let f = OutFrame.request(id: "n1", node: "op-box1", method: "ps", params: .object([:]), trace: "00000000000000ab")
        XCTAssertEqual(try f.encoded(), #"{"id":"n1","method":"ps","node":"op-box1","params":{},"trace":"00000000000000ab"}"#)
    }

    func testTerminalFrames() throws {
        XCTAssertEqual(try OutFrame.data(id: "n2", bytes: Data("ls\r".utf8)).encoded(), #"{"data":"bHMN","id":"n2","type":"data"}"#)
        XCTAssertEqual(try OutFrame.control(id: "n2", control: .resize(cols: 100, rows: 30)).encoded(),
                       #"{"control":{"cols":100,"kind":"resize","rows":30},"id":"n2","type":"control"}"#)
        XCTAssertEqual(try OutFrame.end(id: "n2").encoded(), #"{"id":"n2","type":"end"}"#)
    }

    func testInFrames() throws {
        XCTAssertEqual(try InFrame.decode(#"{"id":"n1","result":null}"#), .result(id: "n1", .null))
        XCTAssertEqual(try InFrame.decode(#"{"id":"n1","result":{"a":1}}"#), .result(id: "n1", .object(["a": .int(1)])))
        XCTAssertEqual(try InFrame.decode(#"{"id":"n1","error":{"code":"forbidden","message":"no","hint":"h"}}"#),
                       .error(id: "n1", WireError(code: "forbidden", message: "no", hint: "h")))
        XCTAssertEqual(try InFrame.decode(#"{"id":"n1","event":{"kind":"sync"}}"#), .event(id: "n1", .object(["kind": .string("sync")])))
        XCTAssertEqual(try InFrame.decode(#"{"id":"n1","data":"bHMN"}"#), .data(id: "n1", Data("ls\r".utf8)))
        XCTAssertEqual(try InFrame.decode(#"{"id":"n1","end":true}"#), .end(id: "n1"))
        XCTAssertEqual(try InFrame.decode(#"{"id":7,"result":{}}"#).id, "7")
        XCTAssertThrowsError(try InFrame.decode(#"{"id":"n1"}"#))
        XCTAssertThrowsError(try InFrame.decode(#"[1]"#))
    }

    func testPSRowDecodesProtocolExample() throws {
        let json = #"""
        {"sessions":[{"name":"claude-1","guid":"0123456789abcdef0123456789abcdef","tool":"claude","state":"needs-you",
        "reason":"ask","since":"2026-10-25T12:00:01.5Z","title":"Fix it","last_line":"Which branch?","dir":"/w","turns":3,
        "unanswered":0,"note":"","role":"worker","pending_questions":1,"viewers":0,"topic":"",
        "latest_question":{"id":"q-000002","question":"Which branch?","recommendation":"main","asked_at":"2026-10-25T12:01:05Z"},
        "questions":[{"id":"q-000002","question":"Which branch?","recommendation":"main","asked_at":"2026-10-25T12:01:05Z"}],
        "context":{"used":1,"window":2,"percent":50,"model":"m"},"unknown_future_key":{"x":1}}],"held":[]}
        """#
        let rows = try JSONDecoder().decode(PSResult.self, from: Data(json.utf8)).sessions
        XCTAssertEqual(rows.count, 1)
        XCTAssertEqual(rows[0].state, .needsYou)
        XCTAssertEqual(rows[0].questions?.first?.recommendation, "main")
        XCTAssertNotNil(WireTime.parse(rows[0].since))
        XCTAssertNotNil(WireTime.parse(rows[0].questions?.first?.askedAt))
    }

    func testUnknownStateKeepsItsText() {
        XCTAssertEqual(SessionState("hibernating"), .other("hibernating"))
        XCTAssertEqual(SessionState("hibernating").raw, "hibernating")
    }

    func testEndpoint() {
        let e = PageEndpoint(base: URL(string: "https://op-mac.example.ts.net:8443")!)
        XCTAssertEqual(e.socketURL?.absoluteString, "wss://op-mac.example.ts.net:8443/ws")
        XCTAssertEqual(e.origin, "https://op-mac.example.ts.net:8443")
        let p = PageEndpoint(base: URL(string: "http://127.0.0.1:7181")!)
        XCTAssertEqual(p.socketURL?.absoluteString, "ws://127.0.0.1:7181/ws")
    }

    func testKeyLink() {
        let l = PageSignIn.parseKeyLink(" http://host.example:7181/?key=abc_DEF-1 \n")
        XCTAssertEqual(l?.base.absoluteString, "http://host.example:7181")
        XCTAssertEqual(l?.key, "abc_DEF-1")
        XCTAssertNil(PageSignIn.parseKeyLink("http://host.example:7181/"))
        XCTAssertNil(PageSignIn.parseKeyLink("ftp://host/?key=a"))
        XCTAssertEqual(PageSignIn.cookie(fromSetCookie: "op_page=v1; Path=/; Expires=Mon, 01 Jan 2027 00:00:00 GMT; HttpOnly"), "op_page=v1")
        XCTAssertEqual(PageSignIn.cookie(fromSetCookie: "other=1, op_page_s=v2; Path=/"), "op_page_s=v2")
    }
}

/// Holds the app to docs/app-api.json, as `TestAppContract` holds the Go relay (docs/APPS.md).
final class AppContractTests: XCTestCase {
    struct Contract: Decodable {
        var methods: [String]
        var terminal_controls: [String]
    }

    func contract() throws -> Contract {
        var url = URL(fileURLWithPath: #filePath)
        for _ in 0..<5 { url.deleteLastPathComponent() } // Tests/OperatorCoreTests/x.swift -> repo root
        return try JSONDecoder().decode(Contract.self, from: Data(contentsOf: url.appendingPathComponent("docs/app-api.json")))
    }

    func testMethodsMatch() throws {
        let c = try contract()
        XCTAssertEqual(AppContract.methods, Set(c.methods))
        XCTAssertTrue(OperatorAPI.relayedMethods.isSubset(of: Set(c.methods)), "\(OperatorAPI.relayedMethods.subtracting(c.methods))")
        XCTAssertTrue(OperatorAPI.pageMethods.isDisjoint(with: Set(c.methods)))
    }

    func testTerminalControlsMatch() throws {
        XCTAssertEqual(TerminalControl.allKinds, try contract().terminal_controls)
    }
}
