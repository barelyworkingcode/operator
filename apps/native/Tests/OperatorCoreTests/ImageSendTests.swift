import XCTest
@testable import OperatorCore

final class ImageSendTests: XCTestCase {
    private static let png = Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D])
    private static let jpeg = Data([0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10])
    private static let gif89 = Data("GIF89a\u{01}\u{00}\u{01}\u{00}".utf8)
    private static let gif87 = Data("GIF87a\u{01}\u{00}\u{01}\u{00}".utf8)
    private static let webp = Data("RIFF\u{10}\u{00}\u{00}\u{00}WEBPVP8 ".utf8)

    func testDetectMIME() {
        XCTAssertEqual(ImageAttachment.detectMIME(Self.png), "image/png")
        XCTAssertEqual(ImageAttachment.detectMIME(Self.jpeg), "image/jpeg")
        XCTAssertEqual(ImageAttachment.detectMIME(Self.gif89), "image/gif")
        XCTAssertEqual(ImageAttachment.detectMIME(Self.gif87), "image/gif")
        XCTAssertEqual(ImageAttachment.detectMIME(Self.webp), "image/webp")
        XCTAssertNil(ImageAttachment.detectMIME(Data("not an image".utf8)))
        XCTAssertNil(ImageAttachment.detectMIME(Data([0x89, 0x50])))
        XCTAssertNil(ImageAttachment.detectMIME(Data()))
    }

    func testValidationEnforcesCountSizeAndType() {
        let valid = [
            ImageAttachment(name: "a.png", data: Self.png),
            ImageAttachment(name: "b.jpg", data: Self.jpeg),
            ImageAttachment(name: "c.gif", data: Self.gif89),
            ImageAttachment(name: "d.webp", data: Self.webp),
        ]
        XCTAssertNoThrow(try ImageAttachment.validate(valid))

        let five = valid + [ImageAttachment(name: "e.png", data: Self.png)]
        XCTAssertThrowsError(try ImageAttachment.validate(five)) { err in
            XCTAssertEqual(err as? ImageAttachment.ValidationError, .tooMany(count: 5, max: 4))
        }

        let badType = [ImageAttachment(name: "notes.txt", data: Data("hello".utf8))]
        XCTAssertThrowsError(try ImageAttachment.validate(badType)) { err in
            XCTAssertEqual(err as? ImageAttachment.ValidationError, .unsupportedType(name: "notes.txt"))
        }

        let empty = [ImageAttachment(name: "empty.png", data: Data())]
        XCTAssertThrowsError(try ImageAttachment.validate(empty)) { err in
            XCTAssertEqual(err as? ImageAttachment.ValidationError, .emptyData(name: "empty.png"))
        }

        let big = Self.png + Data(repeating: 0, count: ImageAttachment.maxTotalBytes)
        XCTAssertThrowsError(try ImageAttachment.validate([ImageAttachment(name: "big.png", data: big)])) { err in
            XCTAssertEqual(err as? ImageAttachment.ValidationError, .tooLarge(bytes: big.count, max: ImageAttachment.maxTotalBytes))
        }
    }

    @MainActor
    private func until(_ cond: @escaping @MainActor () -> Bool) async throws {
        let end = Date().addingTimeInterval(3)
        while !cond() {
            if Date() > end { XCTFail("timed out"); return }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
    }

    @MainActor
    func testSendWithImagesSettlesAndCachesBytes() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let ref = SessionRef(node: "local", name: "chat1")
        await page.add(SessionRow(name: "chat1", state: .idle, tool: "claude"))
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        try await until { store.connection == .live && store.row(ref) != nil }
        store.opened(ref)

        let att1 = ImageAttachment(name: "shot.png", data: Self.png)
        let att2 = ImageAttachment(name: "photo.jpg", data: Self.jpeg)
        let ok = await store.send(ref, text: "see attached", images: [att1, att2])
        XCTAssertTrue(ok)

        try await until {
            store.transcripts[ref]?.last?.kind == "user" && (store.pending[ref]?.isEmpty ?? true)
        }
        let last = try XCTUnwrap(store.transcripts[ref]?.last)
        XCTAssertEqual(last.text, "see attached")
        XCTAssertEqual(last.images?.count, 2)
        XCTAssertEqual(last.images?[0].type, "image/png")
        XCTAssertEqual(last.images?[1].type, "image/jpeg")

        let fetched = try await store.image(ref, id: try XCTUnwrap(last.images?.first?.id))
        XCTAssertEqual(fetched.data, Self.png)
        store.stop()
    }


    @MainActor
    func testMultilineTextWithThreeImagesSettlesOnEcho() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.setRewriteEcho { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
        let ref = SessionRef(node: "local", name: "chat1")
        await page.add(SessionRow(name: "chat1", state: .idle, tool: "claude"))
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        try await until { store.connection == .live && store.row(ref) != nil }
        store.opened(ref)

        let imgs = [ImageAttachment(name: "a.png", data: Self.png), ImageAttachment(name: "b.jpg", data: Self.jpeg),
                    ImageAttachment(name: "c.gif", data: Self.gif89)]
        let ok = await store.send(ref, text: "first line\r\nsecond line\n\nthird\n", images: imgs)
        XCTAssertTrue(ok)
        try await until { store.transcripts[ref]?.last?.kind == "user" && (store.pending[ref]?.isEmpty ?? true) }
        XCTAssertEqual(store.transcripts[ref]?.last?.images?.count, 3)
        store.stop()
    }

    @MainActor
    func testIdleSweepSettlesARewrittenEcho() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.setRewriteEcho { "[wrapped] " + $0 }
        let ref = SessionRef(node: "local", name: "chat1")
        await page.add(SessionRow(name: "chat1", state: .idle, tool: "claude"))
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        try await until { store.connection == .live && store.row(ref) != nil }
        store.opened(ref)

        let ok = await store.send(ref, text: "do the thing\n", images: [ImageAttachment(name: "a.png", data: Self.png)])
        XCTAssertTrue(ok)
        try await until { store.transcripts[ref]?.last?.kind == "user" }
        XCTAssertEqual(store.pending[ref]?.count, 1, "the rewritten echo matches nothing")
        await page.reply(ref, text: "done")
        try await until { store.pending[ref]?.isEmpty ?? true }
        store.stop()
    }

    @MainActor
    func testSendImagesOnlyWithoutText() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let ref = SessionRef(node: "local", name: "chat1")
        await page.add(SessionRow(name: "chat1", state: .idle, tool: "claude"))
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        try await until { store.connection == .live && store.row(ref) != nil }
        store.opened(ref)

        let ok = await store.send(ref, text: "", images: [ImageAttachment(name: "clip.webp", data: Self.webp)])
        XCTAssertTrue(ok)
        try await until {
            store.transcripts[ref]?.last?.images?.count == 1 && (store.pending[ref]?.isEmpty ?? true)
        }
        XCTAssertEqual(store.transcripts[ref]?.last?.images?.first?.type, "image/webp")
        store.stop()
    }

    @MainActor
    func testInvalidImageFailsPendingWithoutCrashing() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        let ref = SessionRef(node: "local", name: "chat1")
        await page.add(SessionRow(name: "chat1", state: .idle, tool: "claude"))
        let store = MeshStore(connector: MockConnector(page: page))
        store.start()
        try await until { store.connection == .live && store.row(ref) != nil }

        let ok = await store.send(ref, text: "bad", images: [ImageAttachment(name: "bad.bin", data: Data([1, 2, 3]))])
        XCTAssertFalse(ok)
        XCTAssertEqual(store.pending[ref]?.count, 1)
        XCTAssertTrue(store.pending[ref]?.first?.isFailed ?? false)
        store.stop()
    }

    func testMockPageRejectsInvalidImagePayloadOverWire() async throws {
        let page = MockPage(nodes: [NodeInfo(name: "local", kind: "local")])
        await page.add(SessionRow(name: "chat1", state: .idle, tool: "claude"))
        let conn = try await MockConnector(page: page).connect()
        let client = PageClient(connection: conn)
        await client.start()

        do {
            _ = try await client.call("send", node: "local", params: .object([
                "name": .string("chat1"),
                "text": .string(""),
                "images": .array([.object(["name": .string("bad.bin"), "data": .string(Data([1, 2, 3]).base64EncodedString())])]),
            ]))
            XCTFail("expected bad_params")
        } catch let e as WireError {
            XCTAssertEqual(e.code, "bad_params")
        }
        await client.close()
    }
}
