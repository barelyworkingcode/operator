import Foundation
import XCTest
@testable import OperatorCore

final class KeepaliveTests: XCTestCase {
    private final class Counter: @unchecked Sendable {
        private let lock = NSLock()
        private var value = 0
        var count: Int { lock.withLock { value } }
        func inc() { lock.withLock { value += 1 } }
    }

    /// A FrameConnection wrapper that attaches a KeepaliveMonitor and drops the underlying MockConnection on timeout.
    private final class StallingConnection: FrameConnection, @unchecked Sendable {
        let inner: MockConnection
        let monitor: KeepaliveMonitor
        var incoming: AsyncThrowingStream<String, Error> { inner.incoming }

        init(inner: MockConnection, interval: TimeInterval, timeout: TimeInterval, ping: @escaping @Sendable () async throws -> Void) {
            self.inner = inner
            self.monitor = KeepaliveMonitor(interval: interval, timeout: timeout, ping: ping, onTimeout: {
                inner.drop()
            })
        }

        func send(_ text: String) async throws { try await inner.send(text) }
        func close() {
            monitor.cancel()
            inner.close()
        }
    }

    private final class StallingConnector: FrameConnector, @unchecked Sendable {
        let page: MockPage
        private let lock = NSLock()
        private var _stalled = false
        var stalled: Bool {
            get { lock.withLock { _stalled } }
            set { lock.withLock { _stalled = newValue } }
        }
        var label: String { "stall-mock" }

        init(_ page: MockPage) { self.page = page }

        func connect() async throws -> FrameConnection {
            let inner = try await MockConnector(page: page).connect() as! MockConnection
            return StallingConnection(inner: inner, interval: 0.04, timeout: 0.05) { [weak self] in
                guard let self else { throw ClientError.connectionLost }
                if self.stalled {
                    // Simulate SIGSTOP silent stall: pong never arrives.
                    try await Task.sleep(nanoseconds: 10_000_000_000)
                }
            }
        }
    }

    func testKeepaliveTriggersOnHungPing() async throws {
        let fired = Counter()
        let monitor = KeepaliveMonitor(
            interval: 0.03,
            timeout: 0.04,
            ping: { try await Task.sleep(nanoseconds: 5_000_000_000) },
            onTimeout: { fired.inc() }
        )
        defer { monitor.cancel() }

        let deadline = Date().addingTimeInterval(1.0)
        while fired.count == 0 && Date() < deadline {
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTAssertEqual(fired.count, 1)
    }

    func testKeepaliveStaysAliveWhenPongsSucceed() async throws {
        let pings = Counter()
        let timeouts = Counter()
        let monitor = KeepaliveMonitor(
            interval: 0.02,
            timeout: 0.2,
            ping: { pings.inc() },
            onTimeout: { timeouts.inc() }
        )
        defer { monitor.cancel() }
        let deadline = Date().addingTimeInterval(2.0)
        while pings.count < 2 && Date() < deadline {
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        monitor.cancel()
        XCTAssertGreaterThanOrEqual(pings.count, 2)
        XCTAssertEqual(timeouts.count, 0)
    }

    @MainActor
    func testSilentStallTransitionsMeshStoreToLostAndReconnects() async throws {
        let page = await MockPage.demo()
        let connector = StallingConnector(page)
        let store = MeshStore(connector: connector)
        store.start()
        defer { store.stop() }

        let deadline1 = Date().addingTimeInterval(3)
        while store.connection != .live && Date() < deadline1 {
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTAssertEqual(store.connection, .live)

        // Simulate silent SIGSTOP stall: no TCP FIN, just missed pongs.
        connector.stalled = true
        let deadline2 = Date().addingTimeInterval(2)
        while store.connection == .live && Date() < deadline2 {
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        if case .lost = store.connection {} else {
            XCTFail("expected .lost after silent stall, got \(store.connection)")
        }

        // Recover: store reconnects automatically.
        connector.stalled = false
        let deadline3 = Date().addingTimeInterval(4)
        while store.connection != .live && Date() < deadline3 {
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTAssertEqual(store.connection, .live)
    }
}
