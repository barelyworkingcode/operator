import XCTest
@testable import OperatorActivity
@testable import OperatorCore
@testable import OperatorUI

final class AtelierTests: XCTestCase {
    func testRoleFromPSFields() {
        let cases: [(SessionRow, SessionRole, String)] = [
            (SessionRow(name: "chief", state: .idle, role: "chief"), .chief, "◆"),
            (SessionRow(name: "pm-a", state: .idle, role: "chief", leadOf: "1a2b"), .topicPM, "▲"),
            (SessionRow(name: "pm-login", state: .needsYou, role: "chief", topic: "1a2b"), .topicPM, "▲"),
            (SessionRow(name: "w1", state: .busy, topic: "1a2b"), .worker, "●"),
        ]
        for (row, want, glyph) in cases {
            let got = SessionRole(role: row.role, leadOf: row.leadOf, topic: row.topic)
            XCTAssertEqual(got, want, row.name)
            XCTAssertEqual(got.glyph, glyph, row.name)
        }
    }
}
