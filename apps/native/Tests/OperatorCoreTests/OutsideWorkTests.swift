import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class OutsideWorkTests: XCTestCase {
    /// Work outside a turn, read from the `run` and `waiting` keys of a node's `ps` rows: overdue, running, waiting, finished.
    func testOutsideWork() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        for row in [
            #"{"name": "sh2", "state": "running", "run": {"command": "go test ./...", "since": "2026-12-24T16:50:00Z", "ended_at": "2026-12-24T17:16:00Z"}}"#,
            #"{"name": "lead-698", "state": "idle", "waiting": {"until": "2026-12-24T17:26:00Z", "what": "Release pipeline run 412", "since": "2026-12-24T16:41:00Z"}}"#,
            #"{"name": "w1", "state": "idle", "run": {"command": "sleep 600", "since": "2026-12-24T17:03:00Z"}}"#,
            #"{"name": "w2", "state": "idle", "waiting": {"until": "2026-12-24T17:16:00Z", "what": "ci", "since": "2026-12-24T17:15:59Z"}}"#,
            #"{"name": "quiet", "state": "idle"}"#,
        ] { await page.add(try JSONDecoder().decode(SessionRow.self, from: Data(row.utf8))) }
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        defer { store.stop() }
        let end = Date().addingTimeInterval(10)
        while store.sessions["local"]?.count != 5 {
            guard Date() < end else { return XCTFail("the node's five rows did not arrive") }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        let now = try XCTUnwrap(ISO8601DateFormatter().date(from: "2026-12-24T17:20:00Z"))
        let items = store.outsideWork(now: now)
        XCTAssertEqual(items.map(\.kind), [.overdue, .running, .waiting, .finished])
        XCTAssertEqual(items.map(\.what), ["ci", "sleep 600", "Release pipeline run 412", "go test ./..."])
        XCTAssertEqual(items.map(\.ref.name), ["w2", "w1", "lead-698", "sh2"])
    }
}
