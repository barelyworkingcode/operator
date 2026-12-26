import Foundation
import XCTest
@testable import OperatorCore

final class GaugeTests: XCTestCase {
    func testDecodesTheGaugesOfAPSRow() throws {
        let json = """
        {"sessions": [{"name": "chief", "state": "idle", "turns": 12, "effort": "high",
          "context": {"used": 43279, "window": 1000000, "percent": 4.3, "model": "claude-sonnet-5-5"},
          "cache": {"tier": "1h", "ttl_s": 3600, "at": "2026-10-29T10:00:00Z", "expires_at": "2026-10-29T11:00:00Z", "read_pct": 77.2},
          "cold_due_at": "2026-10-29T10:55:00Z"},
          {"name": "sh", "state": "running", "terminal": true}]}
        """
        let rows = try JSONDecoder().decode(PSResult.self, from: Data(json.utf8)).sessions
        let r = rows[0]
        XCTAssertEqual(r.turns, 12)
        XCTAssertEqual(r.effort, "high")
        XCTAssertEqual(r.context, ContextFill(used: 43279, window: 1_000_000, percent: 4.3, model: "claude-sonnet-5-5"))
        XCTAssertEqual(r.cache, CacheClock(tier: "1h", ttlS: 3600, at: "2026-10-29T10:00:00Z",
                                           expiresAt: "2026-10-29T11:00:00Z", readPct: 77.2))
        XCTAssertEqual(r.coldDueAt, "2026-10-29T10:55:00Z")
        XCTAssertNil(rows[1].context)
        XCTAssertNil(rows[1].cache)
        XCTAssertNil(rows[1].turns)
    }

    func testDecodesAUsageEvent() throws {
        let json = """
        {"tools": [{"tool": "claude", "label": "Claude", "windows": [{"name": "five_hour", "label": "5 hr", "used": 42, "resets_at": 1760000000}],
                    "taken_at": 1760000000, "stale": true},
                   {"tool": "codex", "label": "Codex", "windows": []}]}
        """
        let tools = try JSONDecoder().decode(UsageResult.self, from: Data(json.utf8)).tools
        XCTAssertEqual(tools, [
            UsageReading(tool: "claude", label: "Claude",
                         windows: [UsageWindow(name: "five_hour", label: "5 hr", used: 42, resetsAt: 1_760_000_000)],
                         takenAt: 1_760_000_000, stale: true),
            UsageReading(tool: "codex", label: "Codex", windows: []),
        ])
    }

    func testFormatsContextCacheAndUsage() {
        XCTAssertEqual(GaugeText.tokens(950), "950")
        XCTAssertEqual(GaugeText.tokens(1500), "1.5k")
        XCTAssertEqual(GaugeText.tokens(43279), "43k")
        XCTAssertEqual(GaugeText.tokens(1_000_000), "1M")
        XCTAssertEqual(GaugeText.countdown(754), "12:34")
        XCTAssertEqual(GaugeText.countdown(3725), "1:02:05")
        XCTAssertEqual(ContextFill(used: 43279, window: 1_000_000, percent: 4.3).summary, "43k of 1M (4.3%)")
        XCTAssertEqual(ContextFill(used: 43279, window: 1_000_000, percent: 4.3).fraction, 0.043279, accuracy: 1e-9)
        let low = ContextFill(used: 30000, window: 200_000, percent: 15)
        XCTAssertEqual(low.fraction, 0.15, accuracy: 1e-9, "15% is a 15% arc")
        XCTAssertEqual(low.level, .normal)
        XCTAssertEqual(ContextFill(used: 150_000, window: 200_000, percent: 75).level, .high)
        XCTAssertEqual(ContextFill(used: 190_000, window: 200_000, percent: 95).level, .critical)
        XCTAssertEqual(ContextFill(used: 250_000, window: 200_000, percent: 125).fraction, 1, "over the window: a full ring")

        let at = WireTime.parse("2026-10-29T10:00:00Z")!
        let cache = CacheClock(tier: "1h", ttlS: 3600, at: "2026-10-29T10:00:00Z", expiresAt: "2026-10-29T11:00:00Z", readPct: 77.2)
        XCTAssertEqual(cache.label(at: at.addingTimeInterval(2646)), "cache 15:54")
        XCTAssertEqual(cache.remainingFraction(at: at.addingTimeInterval(1800)), 0.5, accuracy: 1e-9)
        XCTAssertEqual(cache.label(at: at.addingTimeInterval(3601)), "cache cold")

        let w = UsageWindow(name: "five_hour", label: "5 hr", used: 83.4, resetsAt: Int64(at.timeIntervalSince1970) + 7500)
        XCTAssertEqual(w.percent, 83)
        XCTAssertEqual(w.level, .warn)
        XCTAssertEqual(w.resets(now: at), "resets in 2 h 5 m")
    }

    @MainActor
    func testTheStoreFollowsUsage() async throws {
        let page = await MockPage.demo()
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        await eventually { store.usage.map(\.tool) == ["claude", "codex"] }
        await page.setUsage([UsageReading(tool: "claude", label: "Claude", windows: [UsageWindow(name: "five_hour", label: "5 hr", used: 90)])])
        await eventually { store.usage.first?.windows.first?.used == 90 }
        store.stop()
    }

    @MainActor
    private func eventually(_ cond: @escaping () -> Bool) async {
        let end = Date().addingTimeInterval(3)
        while !cond() {
            if Date() > end { return XCTFail("timed out") }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
    }
}
