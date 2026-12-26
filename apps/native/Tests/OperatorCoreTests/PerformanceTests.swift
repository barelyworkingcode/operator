import Foundation
import XCTest
@testable import OperatorCore

/// A 200-session mesh and a 5000-entry transcript (`MockPage.large`): reading them, deriving the lists, and paging
/// back stay within loose bounds of CPU time (a debug build on a slow worker; the wait for a busy core does not count),
/// and paging adds without rebuilding.
@MainActor
final class PerformanceTests: XCTestCase {
    let big = SessionRef(node: "local", name: "big")

    func eventually(_ what: String, timeout: Double = 5, _ cond: @escaping () -> Bool) async {
        let end = Date().addingTimeInterval(timeout)
        while !cond() {
            if Date() > end { return XCTFail("timed out waiting for \(what)") }
            try? await Task.sleep(nanoseconds: 5_000_000)
        }
    }

    func seconds(_ f: () async -> Void) async -> Double {
        var from = timespec(), to = timespec()
        clock_gettime(CLOCK_PROCESS_CPUTIME_ID, &from)
        await f()
        clock_gettime(CLOCK_PROCESS_CPUTIME_ID, &to)
        return Double(to.tv_sec - from.tv_sec) + Double(to.tv_nsec - from.tv_nsec) / 1e9
    }

    func live(_ page: MockPage) async -> MeshStore {
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        await eventually("200 sessions") { store.sessions.values.map(\.count).reduce(0, +) == 201 }
        return store
    }

    func testTwoHundredSessionsDeriveFast() async {
        let page = await MockPage.large()
        let store = await live(page)
        defer { store.stop() }
        var groups = 0, inbox = 0
        let t = await seconds {
            for _ in 0..<50 {
                groups += store.groupsByTopic().count + store.groupsByNode().count
                inbox += store.inbox.count
            }
        }
        XCTAssertEqual(inbox / 50, 33, "every sixth session asks")
        XCTAssertGreaterThan(groups, 0)
        print("perf: 50x (groupsByTopic + groupsByNode + inbox) over 200 sessions: \(Int(t * 1000)) ms")
        XCTAssertLessThan(t, 1.0, "one derivation well under 20 ms")
    }

    func testFiveThousandEntriesPageBackWithoutRebuilding() async {
        let page = await MockPage.large()
        let store = await live(page)
        defer { store.stop() }
        store.opened(big)
        await eventually("the tail") { store.transcripts[self.big]?.count == 200 }
        XCTAssertEqual(store.transcripts[big]?.first?.n, 4801)
        XCTAssertTrue(store.hasOlder(big))

        var pages = 0
        let t = await seconds {
            while true {
                let held = store.transcripts[big] ?? []
                guard await store.loadOlder(big) else { break }
                pages += 1
                let now = store.transcripts[big] ?? []
                // Older entries go in front; what was held is the same, in place, so a view keyed by n keeps its rows.
                XCTAssertEqual(Array(now.suffix(held.count)), held)
                XCTAssertEqual(now.count, held.count + min(100, held.first!.n - 1))
            }
        }
        let all = store.transcripts[big] ?? []
        XCTAssertEqual(pages, 48)
        XCTAssertEqual(all.map(\.n), Array(1...5000))
        XCTAssertFalse(store.hasOlder(big))
        print("perf: 48 pages back to 5000 entries: \(Int(t * 1000)) ms")
        XCTAssertLessThan(t, 5.0)
    }

    /// More entries than a page land while the socket is down: the store starts again from the newest page,
    /// with no hole that paging back could not fill.
    func testMoreThanAPageWhileOfflineLeavesNoHole() async {
        let page = await MockPage.large()
        let store = await live(page)
        defer { store.stop() }
        store.opened(big)
        await eventually("the tail") { store.transcripts[self.big]?.last?.n == 5000 }
        store.stop()
        for i in 1...300 { await page.reply(big, text: "while away \(i)") }
        store.start()
        await eventually("the newest after the reconnect") { store.transcripts[self.big]?.last?.n == 5300 }
        let t = store.transcripts[big] ?? []
        XCTAssertEqual(t.map(\.n), Array(5101...5300), "the newest page, contiguous")
        XCTAssertTrue(store.hasOlder(big))
        _ = await store.loadOlder(big)
        XCTAssertEqual(store.transcripts[big]?.map(\.n), Array(5001...5300))
    }
}
