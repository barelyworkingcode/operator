import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif

/// Where a page is and how the app proves itself to it.
public struct PageEndpoint: Sendable, Equatable, Codable {
    /// The page's base, for example `https://op-mac.example.ts.net:8443`.
    public var base: URL
    /// The sign-in cookie: `op_page=<v>` (key link) or `op_page_s=<v>` (passkey). Kept in the Keychain.
    public var cookie: String?

    public init(base: URL, cookie: String? = nil) {
        self.base = base
        self.cookie = cookie
    }

    /// `ws(s)://host[:port]/ws`.
    public var socketURL: URL? {
        guard var c = URLComponents(url: base, resolvingAgainstBaseURL: false) else { return nil }
        c.scheme = (c.scheme == "https") ? "wss" : "ws"
        c.path = "/ws"
        c.query = nil
        c.fragment = nil
        return c.url
    }

    /// The page admits `/ws` only when `Origin` names the request's own host (with its port).
    public var origin: String? {
        guard let c = URLComponents(url: base, resolvingAgainstBaseURL: false), let scheme = c.scheme, let host = c.host else { return nil }
        return c.port.map { "\(scheme)://\(host):\($0)" } ?? "\(scheme)://\(host)"
    }
}

/// How the app connects to a page: directly over the embedded tailnet (`tag:op-human`, no cookie
/// or device header), or with a dev key-link cookie (`op_page=...`).
public enum PageCredential: Sendable, Equatable, Codable {
    case tailnetDirect(base: URL)
    case devCookie(PageEndpoint)

    public var endpoint: PageEndpoint {
        switch self {
        case .tailnetDirect(let base): return PageEndpoint(base: base, cookie: nil)
        case .devCookie(let e): return e
        }
    }
}

/// Periodic ping/pong watchdog that detects silent stalls (e.g., SIGSTOP or dead half-open TCP).
public final class KeepaliveMonitor: @unchecked Sendable {
    private let lock = NSLock()
    private var task: Task<Void, Never>?
    private var stopped = false

    public init(
        interval: TimeInterval = 15,
        timeout: TimeInterval = 10,
        ping: @escaping @Sendable () async throws -> Void,
        onTimeout: @escaping @Sendable () -> Void
    ) {
        guard interval > 0, timeout > 0 else { return }
        let intervalNs = UInt64(max(1, interval * 1_000_000_000))
        let timeoutNs = UInt64(max(1, timeout * 1_000_000_000))
        let zeroTolerance = interval < 1
        self.task = Task { [weak self] in
            while !Task.isCancelled {
                do {
                    if zeroTolerance {
                        try await Task.sleep(for: .nanoseconds(Int64(intervalNs)), tolerance: .zero)
                    } else {
                        try await Task.sleep(nanoseconds: intervalNs)
                    }
                } catch {
                    return
                }
                guard let self, !self.isStopped else { return }
                let ok = await Self.pingWithTimeout(timeoutNs: timeoutNs, ping: ping)
                guard !Task.isCancelled, !self.isStopped else { return }
                if !ok {
                    self.cancel()
                    onTimeout()
                    return
                }
            }
        }
    }

    private var isStopped: Bool { lock.withLock { stopped } }

    public func cancel() {
        let t: Task<Void, Never>? = lock.withLock {
            stopped = true
            let cur = task
            task = nil
            return cur
        }
        t?.cancel()
    }

    /// Races `ping` against `timeoutNs` without waiting for a hung ping callback to return.
    private static func pingWithTimeout(
        timeoutNs: UInt64,
        ping: @escaping @Sendable () async throws -> Void
    ) async -> Bool {
        final class Race: @unchecked Sendable {
            private let lock = NSLock()
            private var cont: CheckedContinuation<Bool, Never>?
            private var done = false
            var timer: Task<Void, Never>?

            func install(_ c: CheckedContinuation<Bool, Never>) {
                lock.withLock { cont = c }
            }

            func finish(_ ok: Bool) {
                let (c, t): (CheckedContinuation<Bool, Never>?, Task<Void, Never>?) = lock.withLock {
                    guard !done else { return (nil, nil) }
                    done = true
                    let c = cont
                    cont = nil
                    let t = timer
                    timer = nil
                    return (c, t)
                }
                t?.cancel()
                c?.resume(returning: ok)
            }
        }

        let race = Race()
        return await withTaskCancellationHandler {
            await withCheckedContinuation { (c: CheckedContinuation<Bool, Never>) in
                race.install(c)
                race.timer = Task {
                    do {
                        try await Task.sleep(nanoseconds: timeoutNs)
                        race.finish(false)
                    } catch {
                        race.finish(false)
                    }
                }
                Task {
                    do {
                        try await ping()
                        race.finish(true)
                    } catch {
                        race.finish(false)
                    }
                }
            }
        } onCancel: {
            race.finish(false)
        }
    }
}

/// A `FrameConnection` over `URLSessionWebSocketTask`. The URLSession is the carrier: the system's
/// network on a device running the Tailscale app, or the embedded tailnet's session (DESIGN.md §1).
public final class WebSocketConnection: NSObject, FrameConnection, @unchecked Sendable {
    public let incoming: AsyncThrowingStream<String, Error>
    private let continuation: AsyncThrowingStream<String, Error>.Continuation
    private let task: URLSessionWebSocketTask
    private let pingInterval: TimeInterval
    private let pongTimeout: TimeInterval
    private let stateLock = NSLock()
    private var keepalive: KeepaliveMonitor?
    private var closed = false

    init(task: URLSessionWebSocketTask, pingInterval: TimeInterval = 15, pongTimeout: TimeInterval = 10) {
        self.task = task
        self.pingInterval = pingInterval
        self.pongTimeout = pongTimeout
        (incoming, continuation) = AsyncThrowingStream<String, Error>.makeStream()
        super.init()
    }

    func run() {
        task.resume()
        receive()
        if pingInterval > 0 && pongTimeout > 0 {
            let monitor = KeepaliveMonitor(
                interval: pingInterval,
                timeout: pongTimeout,
                ping: { [weak self] in
                    guard let self else { throw ClientError.connectionLost }
                    try await self.sendPing()
                },
                onTimeout: { [weak self] in
                    self?.stallTimeout()
                }
            )
            stateLock.withLock { keepalive = monitor }
        }
    }

    private func sendPing() async throws {
        try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
            final class Once: @unchecked Sendable {
                private let lock = NSLock()
                private var cont: CheckedContinuation<Void, Error>?
                init(_ c: CheckedContinuation<Void, Error>) { self.cont = c }
                func resume(_ error: Error?) {
                    let c = lock.withLock { defer { cont = nil }; return cont }
                    if let error { c?.resume(throwing: error) } else { c?.resume() }
                }
            }
            let once = Once(cont)
            task.sendPing { error in
                once.resume(error)
            }
        }
    }

    private func stallTimeout() {
        let shouldClose: Bool = stateLock.withLock {
            guard !closed else { return false }
            closed = true
            keepalive?.cancel()
            keepalive = nil
            return true
        }
        guard shouldClose else { return }
        task.cancel(with: .goingAway, reason: nil)
        continuation.finish(throwing: ClientError.connectionLost)
    }

    private func receive() {
        task.receive { [weak self] result in
            guard let self else { return }
            switch result {
            case .success(.string(let s)):
                self.continuation.yield(s)
                self.receive()
            case .success(.data(let d)):
                self.continuation.yield(String(decoding: d, as: UTF8.self))
                self.receive()
            case .success:
                self.receive()
            case .failure(let e):
                let monitor: KeepaliveMonitor? = self.stateLock.withLock {
                    self.closed = true
                    let m = self.keepalive
                    self.keepalive = nil
                    return m
                }
                monitor?.cancel()
                self.continuation.finish(throwing: Self.refusedUpgrade(self.task, e) ? ClientError.unauthorized : e)
            }
        }
    }

    /// Whether the page answered the upgrade 401. Apple's URLSession keeps the response on the task;
    /// swift-corelibs-foundation does not, and says only "Refused WebSockets upgrade: 401".
    static func refusedUpgrade(_ task: URLSessionTask, _ error: Error) -> Bool {
        if let http = task.response as? HTTPURLResponse { return http.statusCode == 401 }
        var e: NSError? = error as NSError
        while let n = e {
            if n.localizedDescription.hasSuffix("upgrade: 401") { return true }
            e = n.userInfo[NSUnderlyingErrorKey] as? NSError
        }
        return false
    }

    public func send(_ text: String) async throws {
        do {
            try await task.send(.string(text))
        } catch {
            throw Self.refusedUpgrade(task, error) ? ClientError.unauthorized : error
        }
    }

    public func close() {
        let monitor: KeepaliveMonitor? = stateLock.withLock {
            closed = true
            let m = keepalive
            keepalive = nil
            return m
        }
        monitor?.cancel()
        task.cancel(with: .normalClosure, reason: nil)
        continuation.finish()
    }
}

public struct WebSocketConnector: FrameConnector {
    public let endpoint: PageEndpoint
    let sessionProvider: SessionProvider
    public let pingInterval: TimeInterval
    public let pongTimeout: TimeInterval

    public init(endpoint: PageEndpoint, session: URLSession = .shared,
                pingInterval: TimeInterval = 15, pongTimeout: TimeInterval = 10) {
        self.endpoint = endpoint
        self.sessionProvider = { _ in session }
        self.pingInterval = pingInterval
        self.pongTimeout = pongTimeout
    }

    public init(endpoint: PageEndpoint, sessionProvider: @escaping SessionProvider,
                pingInterval: TimeInterval = 15, pongTimeout: TimeInterval = 10) {
        self.endpoint = endpoint
        self.sessionProvider = sessionProvider
        self.pingInterval = pingInterval
        self.pongTimeout = pongTimeout
    }

    public init(credential: PageCredential, sessionProvider: @escaping SessionProvider,
                pingInterval: TimeInterval = 15, pongTimeout: TimeInterval = 10) {
        self.endpoint = credential.endpoint
        self.sessionProvider = sessionProvider
        self.pingInterval = pingInterval
        self.pongTimeout = pongTimeout
    }

    public var label: String { endpoint.base.host ?? endpoint.base.absoluteString }

    public func connect() async throws -> FrameConnection {
        let session = sessionProvider(endpoint.base)
        return try Self.open(endpoint, session: session, pingInterval: pingInterval, pongTimeout: pongTimeout)
    }

    /// Opens `/ws` on the endpoint with its cookie, if any, and `headers` on the upgrade.
    static func open(_ endpoint: PageEndpoint, headers: [String: String] = [:], session: URLSession,
                     pingInterval: TimeInterval = 15, pongTimeout: TimeInterval = 10) throws -> WebSocketConnection {
        guard let url = endpoint.socketURL, let origin = endpoint.origin else {
            throw ClientError.signIn("the page address is not a URL with a host")
        }
        var req = URLRequest(url: url)
        req.setValue(origin, forHTTPHeaderField: "Origin")
        if let cookie = endpoint.cookie { req.setValue(cookie, forHTTPHeaderField: "Cookie") }
        for (k, v) in headers { req.setValue(v, forHTTPHeaderField: k) }
        #if canImport(FoundationNetworking)
        // swift-corelibs-foundation (curl) sends `Connection: keep-alive` on the upgrade, which the page refuses (400).
        // Apple's URLSession sets it itself and reserves the header.
        req.setValue("Upgrade", forHTTPHeaderField: "Connection")
        #endif
        let conn = WebSocketConnection(task: session.webSocketTask(with: req),
                                       pingInterval: pingInterval, pongTimeout: pongTimeout)
        conn.run()
        return conn
    }
}
