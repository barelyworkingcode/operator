import Foundation
import XCTest
@testable import OperatorCore

/// The store when the network or the page goes away: airplane mode, a node restart, a refused key.
/// `Net` stands between the store and a MockPage and fails the way URLSession does.
@MainActor
final class OfflineTests: XCTestCase {
    final class Net: FrameConnector, @unchecked Sendable {
        enum Mode { case up, offline, refused, unauthorized }
        let page: MockPage
        private let lock = NSLock()
        private var _mode = Mode.up
        private var _attempts = 0
        private var _last: MockConnection?

        init(_ page: MockPage) { self.page = page }
        var label: String { "net" }
        var mode: Mode {
            get { lock.withLock { _mode } }
            set { lock.withLock { _mode = newValue } }
        }
        var attempts: Int { lock.withLock { _attempts } }
        var last: MockConnection? { lock.withLock { _last } }

        func connect() async throws -> FrameConnection {
            let mode = lock.withLock { _attempts += 1; return _mode }
            switch mode {
            case .offline: throw URLError(.notConnectedToInternet)
            case .refused: throw URLError(.cannotConnectToHost)
            case .unauthorized: throw ClientError.unauthorized
            case .up:
                let c = try await MockConnector(page: page).connect() as! MockConnection
                lock.withLock { _last = c }
                return Cut(c, net: self)
            }
        }

        /// What happens to the next `send` frame: the page gets it and the socket drops before the answer, or the
        /// socket drops before the page gets it.
        enum CutSend { case delivered, lost }
        private var _cut: CutSend?
        var cutNextSend: CutSend? {
            get { lock.withLock { _cut } }
            set { lock.withLock { _cut = newValue } }
        }
        func takeCut() -> CutSend? { lock.withLock { defer { _cut = nil }; return _cut } }
    }

    final class Cut: FrameConnection, @unchecked Sendable {
        let inner: MockConnection
        let net: Net
        init(_ inner: MockConnection, net: Net) { self.inner = inner; self.net = net }
        var incoming: AsyncThrowingStream<String, Error> { inner.incoming }
        func close() { inner.close() }

        func send(_ text: String) async throws {
            let isSend = (try? JSONDecoder.op.decode(JSONValue.self, from: Data(text.utf8)))?["method"]?.stringValue == "send"
            guard isSend, let cut = net.takeCut() else { return try await inner.send(text) }
            if cut == .delivered { // through another socket, so the answer never reaches this one
                let side = await net.page.connect()
                await side.open()
                try await side.send(text)
                side.close()
            }
            inner.drop()
        }
    }

    let chief = SessionRef(node: "local", name: "chief")

    func eventually(_ what: String, timeout: Double = 3, _ cond: @escaping () -> Bool) async {
        let end = Date().addingTimeInterval(timeout)
        while !cond() {
            if Date() > end { return XCTFail("timed out waiting for \(what)") }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
    }

    func isLost(_ s: MeshStore) -> Bool {
        if case .lost = s.connection { return true }
        return false
    }

    func live(_ page: MockPage) async -> (MeshStore, Net) {
        let net = Net(page)
        let store = MeshStore(connector: net)
        store.start()
        // Wait for both ps and asks on local so inbox assertions never race against the initial refresh.
        await eventually("live") {
            store.connection == .live && store.row(self.chief) != nil && store.asks["local"] != nil
        }
        return (store, net)
    }

    /// Airplane mode: the socket drops and every retry fails at once. What was read stays on screen,
    /// a send says it is not connected, and the store is live again once the network is back.
    func testAirplaneModeKeepsWhatWasReadAndComesBack() async throws {
        let page = await MockPage.demo()
        let (store, net) = await live(page)
        defer { store.stop() }
        let inbox = store.inbox.count
        let rows = store.sessions["local"]?.count ?? 0
        XCTAssertGreaterThan(inbox, 0)

        net.mode = .offline
        net.last?.drop()
        await eventually("lost") { self.isLost(store) }
        await eventually("a failed retry", timeout: 3.5) { net.attempts >= 2 && self.isLost(store) }
        XCTAssertTrue(isLost(store), "still lost while offline")
        XCTAssertFalse(store.credentialRefused, "offline is not a refused key")
        XCTAssertEqual(store.inbox.count, inbox, "the inbox stays")
        XCTAssertEqual(store.sessions["local"]?.count ?? 0, rows, "the session list stays")

        let sent = await store.send(chief, text: "while offline")
        XCTAssertFalse(sent)
        XCTAssertEqual(store.pending[chief]?.last?.status, .failed("not connected"), "the copy says why, for Retry")
        let q = try XCTUnwrap(store.inbox.lazy.compactMap { item -> (SessionRef, Question)? in
            if case .question(let r, _, let q) = item { return (r, q) }
            return nil
        }.first)
        let answered = await store.answer(q.0, question: q.1, text: "yes")
        XCTAssertFalse(answered)
        XCTAssertEqual(store.lastError, "answer \(q.0): not connected")

        net.mode = .up
        await eventually("live once the network is back", timeout: 5) { store.connection == .live }
        let again = await store.send(chief, text: "back")
        XCTAssertTrue(again, store.lastError ?? "")
    }

    /// The app going to the background while it waits to retry: nothing reconnects until `start`.
    func testStopCancelsThePendingRetry() async throws {
        let page = await MockPage.demo()
        let (store, net) = await live(page)
        net.mode = .offline
        net.last?.drop()
        await eventually("lost") { self.isLost(store) }
        store.stop()
        XCTAssertEqual(store.connection, .idle)
        let tries = net.attempts
        net.mode = .up
        try await Task.sleep(nanoseconds: 1_500_000_000)
        XCTAssertEqual(net.attempts, tries, "no retry after stop")
        XCTAssertEqual(store.connection, .idle)
        store.start()
        await eventually("live after start") { store.connection == .live }
        store.stop()
    }

    /// A node restart: the socket drops, connecting is refused for a while, then the page is back.
    /// A reply that landed meanwhile shows in the session that was open, and the question it raised in the inbox.
    func testNodeRestartReadsWhatChangedMeanwhile() async throws {
        let page = await MockPage.demo()
        let (store, net) = await live(page)
        defer { store.stop() }
        store.opened(chief)
        await eventually("transcript") { store.transcripts[self.chief]?.isEmpty == false }
        let before = store.transcripts[chief]?.count ?? 0

        net.mode = .refused
        net.last?.drop()
        await eventually("lost") { self.isLost(store) }
        await page.reply(chief, text: "landed while the node restarted")
        await page.ask(chief, id: "q-restart", question: "Asked while you were away?", recommendation: nil)
        net.mode = .up

        await eventually("live again", timeout: 5) { store.connection == .live }
        await eventually("the question in the inbox") {
            store.inbox.contains { if case .question(_, _, let q) = $0 { return q.id == "q-restart" }; return false }
        }
        await eventually("the reply in the open transcript") {
            (store.transcripts[self.chief]?.count ?? 0) > before
                && store.transcripts[self.chief]?.contains { $0.text == "landed while the node restarted" } == true
        }
    }

    /// The socket drops after the page took the message, before its answer. The copy is cut off, not failed,
    /// and the transcript read on reconnect settles it, so Retry is never offered for a message that arrived.
    func testASendCutOffAfterDeliverySettlesOnReconnect() async throws {
        let page = await MockPage.demo()
        let (store, net) = await live(page)
        defer { store.stop() }
        store.opened(chief)
        await eventually("transcript") { store.transcripts[self.chief]?.isEmpty == false }
        net.cutNextSend = .delivered
        net.mode = .offline
        let sent = await store.send(chief, text: "cut off after delivery")
        XCTAssertFalse(sent)
        XCTAssertEqual(store.pending[chief]?.map(\.status), [.interrupted])
        let held = await page.transcript(chief)
        XCTAssertEqual(held.last?.text, "cut off after delivery", "the page holds it")
        net.mode = .up
        await eventually("live again", timeout: 5) { store.connection == .live }
        await eventually("the copy settles from the transcript") { (store.pending[self.chief] ?? []).isEmpty }
        XCTAssertEqual(store.transcripts[chief]?.filter { $0.text == "cut off after delivery" }.count, 1)
    }

    /// The socket drops before the page took it: the copy stays cut off after the reconnect, for Retry.
    func testASendLostOnADropStaysForRetry() async throws {
        let page = await MockPage.demo()
        let (store, net) = await live(page)
        defer { store.stop() }
        store.opened(chief)
        net.cutNextSend = .lost
        net.mode = .offline
        let sent = await store.send(chief, text: "lost on the way")
        XCTAssertFalse(sent)
        XCTAssertTrue(store.settling.contains(chief), "marked settling while cut off")
        XCTAssertFalse(store.canRetryInterrupted(chief))
        net.mode = .up
        await eventually("live again", timeout: 5) { store.connection == .live }
        await eventually("settled and ready for retry", timeout: 3) { store.canRetryInterrupted(self.chief) }
        XCTAssertEqual(store.pending[chief]?.map(\.status), [.interrupted])
        let held = await page.transcript(chief)
        XCTAssertFalse(held.contains { $0.text == "lost on the way" })
        let retried = await store.send(chief, text: "lost on the way")
        XCTAssertTrue(retried)
    }

    /// A refusal from the page is certain: failed, with its reason.
    func testARefusedSendFails() async throws {
        let page = await MockPage.demo()
        let (store, _) = await live(page)
        defer { store.stop() }
        let ghost = SessionRef(node: "local", name: "no-such-session")
        let sent = await store.send(ghost, text: "x")
        XCTAssertFalse(sent)
        guard case .failed? = store.pending[ghost]?.first?.status else {
            return XCTFail("refused: \(String(describing: store.pending[ghost]))")
        }
    }

    /// A revoked or expired key: the page refuses the upgrade. The store says so and does not retry;
    /// `start` (after signing in or pairing again) tries once more.
    func testAnExpiredKeyIsNotRetried() async throws {
        let page = await MockPage.demo()
        let (store, net) = await live(page)
        defer { store.stop() }
        net.mode = .unauthorized
        net.last?.drop()
        await eventually("lost") { self.isLost(store) }
        await eventually("one refused attempt", timeout: 3) { net.attempts == 2 }
        await eventually("refused") { store.credentialRefused }
        try await Task.sleep(nanoseconds: 1_500_000_000)
        XCTAssertEqual(net.attempts, 2, "a refused key is not retried")

        net.mode = .up
        store.start()
        XCTAssertFalse(store.credentialRefused)
        await eventually("live with the new key") { store.connection == .live }
    }

    /// A key refused on the very first connect (the app opens after the device was removed).
    func testAKeyRefusedAtFirstConnect() async throws {
        let page = await MockPage.demo()
        let net = Net(page)
        net.mode = .unauthorized
        let store = MeshStore(connector: net)
        store.start()
        defer { store.stop() }
        await eventually("refused") { store.credentialRefused && self.isLost(store) }
        try await Task.sleep(nanoseconds: 1_200_000_000)
        XCTAssertEqual(net.attempts, 1)
        XCTAssertTrue(store.nodes.isEmpty)
    }

    /// One peer of the mesh goes offline while the page stays: the node shows offline, the store stays live.
    func testAPeerGoingOfflineKeepsTheStoreLive() async throws {
        let page = await MockPage.demo()
        let (store, _) = await live(page)
        defer { store.stop() }
        XCTAssertTrue(store.nodes.first { $0.name == "op-box1" }?.online == true)
        await page.setOnline("op-box1", false)
        await eventually("op-box1 offline") { store.nodes.first { $0.name == "op-box1" }?.online == false }
        XCTAssertEqual(store.connection, .live)
        await page.setOnline("op-box1", true)
        await eventually("op-box1 back") { store.nodes.first { $0.name == "op-box1" }?.online == true }
    }
}
