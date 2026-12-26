import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class DetailTests: XCTestCase {
    let ref = SessionRef(node: "local", name: "w")

    func live(_ page: MockPage) async throws -> MeshStore {
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        let end = Date().addingTimeInterval(3)
        while !(store.connection == .live && store.sessions["local"] != nil) {
            if Date() > end { XCTFail("timed out"); break }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        return store
    }

    func testEntryDecodesImages() throws {
        let json = #"{"n":3,"kind":"user","text":"look","images":[{"id":"m-000003-1","name":"a.png","type":"image/png","bytes":12}]}"#
        let e = try JSONDecoder().decode(TranscriptEntry.self, from: Data(json.utf8))
        XCTAssertEqual(e.images, [ImageInfo(id: "m-000003-1", name: "a.png", type: "image/png", bytes: 12)])
    }

    func testImageFetchedOnceAndCached() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.add(SessionRow(name: "w", state: .idle))
        await page.addImage(ref, id: "m-000001-1", bytes: Data([1, 2, 3]))
        let store = try await live(page)
        defer { store.stop() }
        let a = try await store.image(ref, id: "m-000001-1")
        let b = try await store.image(ref, id: "m-000001-1")
        XCTAssertEqual(a.data, Data([1, 2, 3]))
        XCTAssertEqual(a.info.type, "image/png")
        XCTAssertEqual(a, b)
        let reads = await page.imageReadCount
        XCTAssertEqual(reads, 1)
    }

    func testImageMissingIsNotFound() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.add(SessionRow(name: "w", state: .idle))
        let store = try await live(page)
        defer { store.stop() }
        do {
            _ = try await store.image(ref, id: "m-000009-1")
            XCTFail("expected an error")
        } catch let e as DetailError {
            guard case .notFound = e else { return XCTFail("\(e)") }
        }
    }

    func testImageCacheDropsOldestPastItsBytes() {
        var c = ImageCache(limit: 10)
        func key(_ s: String) -> DetailKey { DetailKey(ref: SessionRef(node: "n", name: "s"), id: s) }
        func img(_ n: Int) -> ImageData { ImageData(info: ImageInfo(id: "x", name: "x", type: "image/png", bytes: n), data: Data(count: n)) }
        c.put(key("a"), img(4))
        c.put(key("b"), img(4))
        XCTAssertNotNil(c.get(key("a"))) // a is now newer than b
        c.put(key("c"), img(4))
        XCTAssertNil(c.get(key("b")))
        XCTAssertNotNil(c.get(key("a")))
        XCTAssertNotNil(c.get(key("c")))
        XCTAssertLessThanOrEqual(c.bytes, 10)
        c.put(key("big"), img(11))
        XCTAssertNil(c.get(key("big")), "larger than the whole cache")
    }

    func testToolCallDetailsCachedWhenFinished() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let entries = [TranscriptEntry(n: 1, kind: "user", text: "go"), TranscriptEntry(n: 2, kind: "tool", text: "Bash: ls", tool: "Bash")]
        await page.add(SessionRow(name: "w", state: .idle), entries: entries)
        await page.addCall(ref, n: 2, ToolCallDetails(input: "ls", output: "a\nb", failed: false, pending: false))
        let store = try await live(page)
        defer { store.stop() }
        let d = try await store.toolCall(session: ref, index: 2)
        XCTAssertEqual(d, ToolCallDetails(input: "ls", output: "a\nb"))
        _ = try await store.toolCall(session: ref, index: 2)
        let reads = await page.callReadCount
        XCTAssertEqual(reads, 1)
    }

    func testPendingCallIsReadAgain() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.add(SessionRow(name: "w", state: .busy), entries: [TranscriptEntry(n: 1, kind: "tool", text: "Bash: sleep", tool: "Bash")])
        await page.addCall(ref, n: 1, ToolCallDetails(input: "sleep 5", output: "", pending: true))
        let store = try await live(page)
        defer { store.stop() }
        let a = try await store.toolCall(session: ref, index: 1)
        XCTAssertTrue(a.pending)
        await page.addCall(ref, n: 1, ToolCallDetails(input: "sleep 5", output: "done", failed: true))
        let b = try await store.toolCall(session: ref, index: 1)
        XCTAssertEqual(b.output, "done")
        XCTAssertTrue(b.failed)
    }

    func testToolCallErrorsAreTyped() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let entries = [TranscriptEntry(n: 1, kind: "user", text: "go"), TranscriptEntry(n: 2, kind: "tool", text: "Read: x", tool: "Read")]
        await page.add(SessionRow(name: "w", state: .idle), entries: entries)
        let store = try await live(page)
        defer { store.stop() }
        do {
            _ = try await store.toolCall(session: ref, index: 1)
            XCTFail("a user entry is not a call")
        } catch let e as DetailError {
            guard case .notFound = e else { return XCTFail("\(e)") }
        }
        do {
            _ = try await store.toolCall(session: ref, index: 2)
            XCTFail("the adapter cannot read this call")
        } catch let e as DetailError {
            XCTAssertEqual(e, .unavailable)
        }
    }

    func testNotConnected() async throws {
        let store = MeshStore(connector: MockConnector(page: MockPage()))
        do {
            _ = try await store.toolCall(session: ref, index: 1)
            XCTFail()
        } catch let e as DetailError {
            XCTAssertEqual(e, .notConnected)
        }
    }
}
