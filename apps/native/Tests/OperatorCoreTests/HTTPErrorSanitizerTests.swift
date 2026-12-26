import XCTest
import Foundation
@testable import OperatorCore

final class HTTPErrorSanitizerTests: XCTestCase {
    func testJSONErrorPreserved() {
        let body = Data(#"{"error":"device not admitted by tailnet policy"}"#.utf8)
        XCTAssertEqual(
            HTTPErrorSanitizer.message(status: 403, body: body, contentType: "application/json"),
            "device not admitted by tailnet policy"
        )
    }

    func testHTMLErrorSanitized() {
        let html = Data("<!doctype html><html><body><h1>502 Bad Gateway</h1></body></html>".utf8)
        XCTAssertEqual(
            HTTPErrorSanitizer.message(status: 502, body: html, contentType: "text/html; charset=utf-8"),
            "The page returned a server error (HTTP 502)."
        )
        XCTAssertEqual(
            HTTPErrorSanitizer.message(status: 403, body: html, contentType: nil),
            "Access denied by the page (HTTP 403)."
        )
    }

    func testPlainTextCappedToSingleSentence() {
        let longText = Data((String(repeating: "word ", count: 80) + "\nsecond line").utf8)
        let msg = HTTPErrorSanitizer.message(status: 500, body: longText, contentType: "text/plain")
        XCTAssertFalse(msg.contains("\n"))
        XCTAssertTrue(msg.count <= 201)
        XCTAssertTrue(msg.hasSuffix("…"))
    }
}
