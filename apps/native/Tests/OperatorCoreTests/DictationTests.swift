import XCTest
@testable import OperatorCore

final class DictationTests: XCTestCase {
    private func heard(_ results: [(String, Double?)]) -> DictationText {
        var d = DictationText()
        for (s, start) in results { d.update(s, start: start) }
        return d
    }

    func testProgressivePartialsReplaceEachOther() {
        let d = heard([("Send", 0.4), ("Send the", 0.4), ("Send the report", 0.4)])
        XCTAssertEqual(d.text, "Send the report")
    }

    func testEmptyResultInAPauseKeepsTheTextAndTheNextAppends() {
        let d = heard([("Send the report", 0.4), ("", nil), ("to Acme", nil)])
        XCTAssertEqual(d.text, "Send the report to Acme")
    }

    func testTimestampResettingStartsANewUtterance() {
        let d = heard([("Send the report to the whole team", 6.0), ("Today please", 0.2)])
        XCTAssertEqual(d.text, "Send the report to the whole team Today please")
    }

    func testShorterResultWithAnotherFirstWordStartsANewUtterance() {
        let d = heard([("Send the report to the whole team", nil), ("By Friday", nil)])
        XCTAssertEqual(d.text, "Send the report to the whole team By Friday")
    }

    func testRevisionsDoNotStartANewUtterance() {
        let d = heard([
            ("I scream", 0.4), ("Ice cream", 0.4),
            ("Hello there friend", 1.0), ("hello, there.", 0.8),
        ])
        XCTAssertEqual(d.text, "hello, there.")
    }

    func testPausesAndARolloverAccumulateAndTheFinalEmptyResultKeepsAll() {
        var d = heard([("Send the report", 0.4), ("", nil), ("to Acme", 3.0), ("to Acme by Friday", 3.0)])
        d.commit()
        d.update("Thanks", start: 0.1)
        d.update("Thanks.", start: 0.1)
        d.update("", start: nil)
        XCTAssertEqual(d.text, "Send the report to Acme by Friday Thanks.")
    }

    func testFinalizedPhrasesAppendAndVolatileReplaces() {
        var d = DictationText()
        d.hear("Send the", final: false)
        d.hear("Send the report", final: false)
        d.hear(" Send the report.", final: true)
        d.hear("to Acme", final: false)
        XCTAssertEqual(d.text, "Send the report. to Acme")
        d.hear("to Acme.", final: true)
        XCTAssertEqual(d.text, "Send the report. to Acme.")
    }
}
