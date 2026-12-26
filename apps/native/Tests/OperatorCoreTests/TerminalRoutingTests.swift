import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class TerminalRoutingTests: XCTestCase {
    func testATerminalToolUsesTerminalAndATUIUsesAttach() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.add(SessionRow(name: "sh", state: .running, tool: "shell", terminal: true))
        await page.add(SessionRow(name: "tui", state: .attached, tool: "claude"))
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        defer { store.stop() }
        let end = Date().addingTimeInterval(3)
        while store.row(SessionRef(node: "local", name: "tui")) == nil {
            if Date() > end { return XCTFail("no ps") }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTAssertTrue(store.row(SessionRef(node: "local", name: "tui"))!.inTerminalUI)
        for (name, method) in [("sh", "terminal"), ("tui", "attach")] {
            let opened = await store.terminal(SessionRef(node: "local", name: name))
            let ch = try XCTUnwrap(opened)
            var it = ch.events.makeAsyncIterator()
            let first = try await it.next()
            guard case .attached? = first else { return XCTFail("\(name): \(String(describing: first))") }
            let sent = await page.received
            XCTAssertTrue(sent.contains { $0.contains("\"method\":\"\(method)\"") && $0.contains("\"\(name)\"") }, name)
            let isEnd = { (f: String) in f.contains("\"type\":\"end\"") }
            let ends = (await page.received).filter(isEnd).count
            await ch.drop()
            while (await page.received).filter(isEnd).count == ends {
                if Date() > end { return XCTFail("\(name): the stream did not end") }
                try await Task.sleep(nanoseconds: 10_000_000)
            }
            let detached = (await page.received).contains { $0.contains("\"detach\"") }
            XCTAssertFalse(detached, "\(name): a dropped stream sends no detach")
        }
    }
}
