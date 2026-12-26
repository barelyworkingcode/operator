import Foundation
import Observation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
#if canImport(Network)
import Network
#endif
#if canImport(Darwin)
import Darwin
#elseif canImport(Glibc)
import Glibc
#endif

/// Validation and normalization for embedded tailnet device hostnames (DESIGN.md §1.3).
/// App devices must be named `human-<label>` and must never start with `op-`.
public enum TailnetHostname {
    public static let humanPrefix = "human-"
    public static let forbiddenNodePrefix = "op-"
    public static let maxLength = 63

    /// Normalizes a user-entered device label (e.g. "iphone" or "human-iphone") into a valid `human-<label>` hostname.
    public static func normalize(_ input: String) throws -> String {
        let trimmed = input.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            throw TailnetError.invalidHostname("device label is required")
        }
        let lower = trimmed.lowercased()
        if lower == "op" || lower.hasPrefix(forbiddenNodePrefix) {
            throw TailnetError.invalidHostname("hostname \"\(trimmed)\" is forbidden: app devices must never start with \"op-\"")
        }
        let candidate = trimmed.hasPrefix(humanPrefix) ? trimmed : (humanPrefix + trimmed)
        try validate(candidate)
        return candidate
    }

    /// Validates an already-prefixed hostname (`human-<label>`).
    public static func validate(_ hostname: String) throws {
        guard !hostname.isEmpty else {
            throw TailnetError.invalidHostname("hostname is required (must be human-<label>)")
        }
        let lower = hostname.lowercased()
        if lower == "op" || lower.hasPrefix(forbiddenNodePrefix) {
            throw TailnetError.invalidHostname("hostname \"\(hostname)\" is forbidden: app devices must never start with \"op-\"")
        }
        guard hostname.hasPrefix(humanPrefix) else {
            throw TailnetError.invalidHostname("hostname \"\(hostname)\" must start with \"human-\"")
        }
        guard hostname.count <= maxLength else {
            throw TailnetError.invalidHostname("hostname \"\(hostname)\" exceeds \(maxLength) characters")
        }
        let label = String(hostname.dropFirst(humanPrefix.count))
        guard !label.isEmpty else {
            throw TailnetError.invalidHostname("hostname \"\(hostname)\" must include a label after \"human-\"")
        }
        guard label.first != "-", label.last != "-" else {
            throw TailnetError.invalidHostname("device label must not start or end with '-'")
        }
        let validChars = label.allSatisfy { ch in
            ch.isASCII && (ch.isLowercase || ch.isNumber || ch == "-")
        }
        guard validChars else {
            throw TailnetError.invalidHostname("device label must use only lowercase letters (a-z), digits (0-9), and '-'")
        }
    }

    /// Returns the `<label>` suffix from a `human-<label>` hostname.
    public static func label(from hostname: String) -> String {
        hostname.hasPrefix(humanPrefix) ? String(hostname.dropFirst(humanPrefix.count)) : hostname
    }
}

public enum TailnetError: Error, Sendable, Equatable, LocalizedError {
    case invalidHostname(String)
    case invalidStateDir(String)
    case notLinked(String)
    case bridgeError(String)

    public var errorDescription: String? {
        switch self {
        case .invalidHostname(let m): return m
        case .invalidStateDir(let m): return m
        case .notLinked(let m): return m
        case .bridgeError(let m): return m
        }
    }
}

/// Configuration for starting the embedded tsnet node.
/// `authKey` is a one-time Tailscale auth key (tag:op-human); callers must drop it after `start`.
public struct TailnetConfig: Sendable, Equatable {
    public let label: String
    public let hostname: String
    public let stateDir: URL
    public let authKey: String?
    public let controlURL: String?

    public init(label: String, stateDir: URL, authKey: String? = nil, controlURL: String? = nil) throws {
        let normalized = try TailnetHostname.normalize(label)
        guard !stateDir.path.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            throw TailnetError.invalidStateDir("state directory is required")
        }
        self.hostname = normalized
        self.label = TailnetHostname.label(from: normalized)
        self.stateDir = stateDir
        let trimmedKey = authKey?.trimmingCharacters(in: .whitespacesAndNewlines)
        self.authKey = (trimmedKey?.isEmpty == false) ? trimmedKey : nil
        let trimmedControl = controlURL?.trimmingCharacters(in: .whitespacesAndNewlines)
        self.controlURL = (trimmedControl?.isEmpty == false) ? trimmedControl : nil
    }

    /// Returns a copy with `authKey` cleared so the one-time key is never retained after join.
    public func droppingAuthKey() -> TailnetConfig {
        TailnetConfig(uncheckedLabel: label, hostname: hostname, stateDir: stateDir, controlURL: controlURL)
    }

    private init(uncheckedLabel: String, hostname: String, stateDir: URL, controlURL: String?) {
        self.label = uncheckedLabel
        self.hostname = hostname
        self.stateDir = stateDir
        self.authKey = nil
        self.controlURL = controlURL
    }
}

public enum TailnetState: String, Codable, Sendable, Equatable {
    case stopped
    case starting
    case needsAuth = "needs_auth"
    /// Interactive Tailscale login is pending; `TailnetStatus.authURL` carries the sign-in page.
    case needsLogin = "needs_login"
    case running
    case error
}

/// Status snapshot returned by `op_tsnet_status`.
public struct TailnetStatus: Codable, Sendable, Equatable {
    public var state: TailnetState
    public var proxyAddr: String?
    public var proxyUser: String?
    public var proxyPass: String?
    public var selfDNS: String?
    public var selfIP: String?
    public var nodeID: String?
    public var tailnet: String?
    public var authURL: String?
    public var discoveredChiefURL: String?
    public var error: String?

    enum CodingKeys: String, CodingKey {
        case state
        case proxyAddr = "proxy_addr"
        case proxyUser = "proxy_user"
        case proxyPass = "proxy_pass"
        case selfDNS = "self_dns"
        case selfIP = "self_ip"
        case nodeID = "node_id"
        case tailnet
        case authURL = "auth_url"
        case discoveredChiefURL = "discovered_chief_url"
        case error
    }

    public init(
        state: TailnetState = .stopped,
        proxyAddr: String? = nil,
        proxyUser: String? = nil,
        proxyPass: String? = nil,
        selfDNS: String? = nil,
        selfIP: String? = nil,
        nodeID: String? = nil,
        tailnet: String? = nil,
        authURL: String? = nil,
        discoveredChiefURL: String? = nil,
        error: String? = nil
    ) {
        self.state = state
        self.proxyAddr = proxyAddr
        self.proxyUser = proxyUser
        self.proxyPass = proxyPass
        self.selfDNS = selfDNS
        self.selfIP = selfIP
        self.nodeID = nodeID
        self.tailnet = tailnet
        self.authURL = authURL
        self.discoveredChiefURL = discoveredChiefURL
        self.error = error
    }

    public static let stopped = TailnetStatus(state: .stopped)

    public var isRunning: Bool { state == .running }

    /// The Tailscale sign-in page to open while interactive login is pending; only `https` URLs are offered.
    public var loginURL: URL? {
        guard state == .needsLogin, let raw = authURL, let url = URL(string: raw),
              url.scheme?.lowercased() == "https", let host = url.host, !host.isEmpty else { return nil }
        return url
    }

    /// The chief page the bridge found among the tailnet peers (`tag:op-chief`, else host `op-chief`), when running.
    public var discoveredChief: URL? {
        guard state == .running, let raw = discoveredChiefURL, let url = URL(string: raw),
              url.scheme?.lowercased() == "https", let host = url.host, !host.isEmpty else { return nil }
        return url
    }

    /// Host and port parsed from `proxyAddr` (e.g. `"127.0.0.1:54321"`).
    public var proxyEndpoint: (host: String, port: Int)? {
        guard let addr = proxyAddr, let colon = addr.lastIndex(of: ":") else { return nil }
        let host = String(addr[..<colon])
        let portStr = String(addr[addr.index(after: colon)...])
        guard !host.isEmpty, let port = Int(portStr), port > 0 && port <= 65535 else { return nil }
        return (host, port)
    }

    public var hasProxyCredentials: Bool {
        proxyEndpoint != nil && !(proxyUser ?? "").isEmpty && !(proxyPass ?? "").isEmpty
    }
}

/// Bridge seam between OperatorCore and the Go embedded tsnet C archive.
public protocol TailnetBridge: Sendable {
    var isEmbeddedAvailable: Bool { get }
    func start(config: TailnetConfig) throws -> Int64
    func status(handle: Int64) -> TailnetStatus
    func stop(handle: Int64) throws
    func logout(handle: Int64) throws
    /// A loopback CONNECT proxy that tunnels to `target` (the chief's host:port) alone, for the mockup viewer.
    func mockupProxy(handle: Int64, target: String) throws -> TailnetMockupProxy
    /// Replaces the running node's UDP sockets, which iOS may have reclaimed while the app was suspended.
    func rebind(handle: Int64) throws
}

extension TailnetBridge {
    public func mockupProxy(handle: Int64, target: String) throws -> TailnetMockupProxy {
        throw TailnetError.notLinked("this tailnet bridge has no mockup proxy")
    }

    public func rebind(handle: Int64) throws {
        throw TailnetError.notLinked("this tailnet bridge cannot rebind")
    }
}

/// The answer of `op_tsnet_mockup_proxy`: where the proxy listens and its one-launch credentials.
public struct TailnetMockupProxy: Codable, Sendable, Equatable {
    public var addr: String
    public var user: String
    public var pass: String

    public init(addr: String, user: String, pass: String) {
        self.addr = addr
        self.user = user
        self.pass = pass
    }

    /// Host and port parsed from `addr` (e.g. `"127.0.0.1:54321"`).
    public var endpoint: (host: String, port: Int)? {
        TailnetStatus(state: .running, proxyAddr: addr).proxyEndpoint
    }
}

/// Function table matching the C ABI exported by `apps/native/tsnet-bridge/cabi.go`.
public struct TailnetCSymbols: Sendable {
    public typealias StartFn = @convention(c) (UnsafeMutablePointer<CChar>?, UnsafeMutablePointer<CChar>?, UnsafeMutablePointer<CChar>?, UnsafeMutablePointer<CChar>?) -> UnsafeMutablePointer<CChar>?
    public typealias StatusFn = @convention(c) (Int64) -> UnsafeMutablePointer<CChar>?
    public typealias ActionFn = @convention(c) (Int64) -> UnsafeMutablePointer<CChar>?
    public typealias FreeFn = @convention(c) (UnsafeMutablePointer<CChar>?) -> Void
    public typealias MockupProxyFn = @convention(c) (Int64, UnsafeMutablePointer<CChar>?) -> UnsafeMutablePointer<CChar>?

    public let start: StartFn
    public let status: StatusFn
    public let stop: ActionFn
    public let logout: ActionFn
    public let free: FreeFn
    public let mockupProxy: MockupProxyFn?
    public let rebind: ActionFn?

    public init(start: StartFn, status: StatusFn, stop: ActionFn, logout: ActionFn, free: FreeFn, mockupProxy: MockupProxyFn? = nil,
                rebind: ActionFn? = nil) {
        self.mockupProxy = mockupProxy
        self.rebind = rebind
        self.start = start
        self.status = status
        self.stop = stop
        self.logout = logout
        self.free = free
    }
}

/// Production `TailnetBridge` backed by the Go `op_tsnet_*` C ABI when linked,
/// and a graceful stub when not linked (so `swift test` and `swift run OperatorMac` work without prebuilding).
public final class EmbeddedTailnetBridge: TailnetBridge, @unchecked Sendable {
    private final class SymbolRegistry: @unchecked Sendable {
        private let lock = NSLock()
        private var stored: TailnetCSymbols?
        func set(_ s: TailnetCSymbols) { lock.withLock { stored = s } }
        func get() -> TailnetCSymbols? { lock.withLock { stored } }
    }

    private static let registry = SymbolRegistry()

    /// Registers statically linked `OperatorTSNet` C symbols (called from App entry point when linked).
    public static func register(symbols: TailnetCSymbols) {
        registry.set(symbols)
    }

    private let symbols: TailnetCSymbols?

    public init(symbols: TailnetCSymbols? = nil) {
        if let symbols {
            self.symbols = symbols
        } else if let registered = Self.registry.get() {
            self.symbols = registered
        } else {
            self.symbols = Self.discoverDynamicSymbols()
        }
    }

    public var isEmbeddedAvailable: Bool { symbols != nil }

    public func start(config: TailnetConfig) throws -> Int64 {
        try TailnetHostname.validate(config.hostname)
        guard let sym = symbols else {
            throw TailnetError.notLinked("Embedded tailnet library is not linked in this build. Run apps/native/scripts/build-tsnet.sh --apple and build via Xcode.")
        }
        let raw = config.hostname.withCString { hPtr in
            config.stateDir.path.withCString { dPtr in
                (config.authKey ?? "").withCString { kPtr in
                    (config.controlURL ?? "").withCString { cPtr in
                        sym.start(
                            UnsafeMutablePointer(mutating: hPtr),
                            UnsafeMutablePointer(mutating: dPtr),
                            UnsafeMutablePointer(mutating: kPtr),
                            UnsafeMutablePointer(mutating: cPtr)
                        )
                    }
                }
            }
        }
        guard let raw else {
            throw TailnetError.bridgeError("op_tsnet_start returned null")
        }
        defer { sym.free(raw) }
        let data = Data(String(cString: raw).utf8)
        let resp = try JSONDecoder().decode(StartResponse.self, from: data)
        if let err = resp.error, !err.isEmpty {
            throw TailnetError.bridgeError(err)
        }
        guard let handle = resp.handle, handle > 0 else {
            throw TailnetError.bridgeError("op_tsnet_start returned invalid handle")
        }
        return handle
    }

    public func status(handle: Int64) -> TailnetStatus {
        guard let sym = symbols else {
            return TailnetStatus(state: .stopped, error: "embedded tailnet not linked")
        }
        guard let raw = sym.status(handle) else {
            return TailnetStatus(state: .error, error: "op_tsnet_status returned null")
        }
        defer { sym.free(raw) }
        let data = Data(String(cString: raw).utf8)
        return (try? JSONDecoder().decode(TailnetStatus.self, from: data))
            ?? TailnetStatus(state: .error, error: "could not decode tailnet status")
    }

    public func stop(handle: Int64) throws {
        guard let sym = symbols else { return }
        guard let raw = sym.stop(handle) else { return }
        defer { sym.free(raw) }
        let data = Data(String(cString: raw).utf8)
        if let resp = try? JSONDecoder().decode(ActionResponse.self, from: data), let err = resp.error, !err.isEmpty {
            throw TailnetError.bridgeError(err)
        }
    }

    public func logout(handle: Int64) throws {
        guard let sym = symbols else { return }
        guard let raw = sym.logout(handle) else { return }
        defer { sym.free(raw) }
        let data = Data(String(cString: raw).utf8)
        if let resp = try? JSONDecoder().decode(ActionResponse.self, from: data), let err = resp.error, !err.isEmpty {
            throw TailnetError.bridgeError(err)
        }
    }

    public func rebind(handle: Int64) throws {
        guard let sym = symbols, let fn = sym.rebind else {
            throw TailnetError.notLinked("Embedded tailnet library has no rebind in this build.")
        }
        guard let raw = fn(handle) else { throw TailnetError.bridgeError("op_tsnet_rebind returned null") }
        defer { sym.free(raw) }
        let resp = try JSONDecoder().decode(ActionResponse.self, from: Data(String(cString: raw).utf8))
        if let err = resp.error, !err.isEmpty { throw TailnetError.bridgeError(err) }
    }

    public func mockupProxy(handle: Int64, target: String) throws -> TailnetMockupProxy {
        guard let sym = symbols, let fn = sym.mockupProxy else {
            throw TailnetError.notLinked("Embedded tailnet library has no mockup proxy in this build.")
        }
        let raw = target.withCString { fn(handle, UnsafeMutablePointer(mutating: $0)) }
        guard let raw else { throw TailnetError.bridgeError("op_tsnet_mockup_proxy returned null") }
        defer { sym.free(raw) }
        let resp = try JSONDecoder().decode(MockupProxyResponse.self, from: Data(String(cString: raw).utf8))
        if let err = resp.error, !err.isEmpty { throw TailnetError.bridgeError(err) }
        guard let addr = resp.addr, let user = resp.user, let pass = resp.pass, !user.isEmpty, !pass.isEmpty else {
            throw TailnetError.bridgeError("op_tsnet_mockup_proxy returned no proxy")
        }
        return TailnetMockupProxy(addr: addr, user: user, pass: pass)
    }

    private struct StartResponse: Decodable {
        var handle: Int64?
        var error: String?
    }

    private struct MockupProxyResponse: Decodable {
        var addr: String?
        var user: String?
        var pass: String?
        var error: String?
    }

    private struct ActionResponse: Decodable {
        var ok: Bool?
        var error: String?
    }

    private static func discoverDynamicSymbols() -> TailnetCSymbols? {
        #if canImport(Darwin) || canImport(Glibc)
        #if canImport(Darwin)
        let handle = UnsafeMutableRawPointer(bitPattern: -2) // RTLD_DEFAULT
        #else
        let handle: UnsafeMutableRawPointer? = nil
        #endif
        guard
            let pStart = dlsym(handle, "op_tsnet_start"),
            let pStatus = dlsym(handle, "op_tsnet_status"),
            let pStop = dlsym(handle, "op_tsnet_stop"),
            let pLogout = dlsym(handle, "op_tsnet_logout"),
            let pFree = dlsym(handle, "op_tsnet_free")
        else {
            return nil
        }
        let pMockup = dlsym(handle, "op_tsnet_mockup_proxy")
        let pRebind = dlsym(handle, "op_tsnet_rebind")
        return TailnetCSymbols(
            start: unsafeBitCast(pStart, to: TailnetCSymbols.StartFn.self),
            status: unsafeBitCast(pStatus, to: TailnetCSymbols.StatusFn.self),
            stop: unsafeBitCast(pStop, to: TailnetCSymbols.ActionFn.self),
            logout: unsafeBitCast(pLogout, to: TailnetCSymbols.ActionFn.self),
            free: unsafeBitCast(pFree, to: TailnetCSymbols.FreeFn.self),
            mockupProxy: pMockup.map { unsafeBitCast($0, to: TailnetCSymbols.MockupProxyFn.self) },
            rebind: pRebind.map { unsafeBitCast($0, to: TailnetCSymbols.ActionFn.self) }
        )
        #else
        return nil
        #endif
    }
}

/// Decides whether a URL should route through the embedded tsnet proxy or go direct.
/// Direct loopback (`127.0.0.1`, `localhost`, `::1`) and LAN dev nodes always bypass the proxy.
public enum TailnetRouting {
    public static func isLoopbackHost(_ host: String) -> Bool {
        let h = host.lowercased().trimmingCharacters(in: CharacterSet(charactersIn: "[]"))
        if h == "localhost" || h.hasSuffix(".localhost") || h == "::1" || h == "0.0.0.0" {
            return true
        }
        // Any 127.0.0.0/8 IPv4 loopback
        let parts = h.split(separator: ".")
        if parts.count == 4, parts[0] == "127", parts.allSatisfy({ UInt8($0) != nil }) {
            return true
        }
        return false
    }

    public static func isTailnetHost(_ host: String) -> Bool {
        let h = host.lowercased().trimmingCharacters(in: CharacterSet(charactersIn: "[]"))
        if h.hasSuffix(".ts.net") {
            return true
        }
        // Tailscale IPv4 CGNAT range: 100.64.0.0/10 (100.64.0.0 – 100.127.255.255)
        let parts = h.split(separator: ".")
        if parts.count == 4,
           let a = UInt8(parts[0]),
           let b = UInt8(parts[1]),
           UInt8(parts[2]) != nil,
           UInt8(parts[3]) != nil,
           a == 100, (64...127).contains(b) {
            return true
        }
        // Tailscale IPv6 ULA prefix: fd7a:115c:a1e0::/48
        if h.hasPrefix("fd7a:115c:a1e0:") {
            return true
        }
        return false
    }

    /// True when `url` targets a tailnet address (`*.ts.net`, `100.64.0.0/10`, `fd7a:115c:a1e0::/48`)
    /// and is not a loopback address.
    public static func shouldUseProxy(for url: URL) -> Bool {
        guard let host = url.host, !host.isEmpty else { return false }
        if isLoopbackHost(host) { return false }
        return isTailnetHost(host)
    }
}

/// Builds `URLSession` instances configured to tunnel HTTPS and `wss://` traffic
/// through the embedded tsnet loopback HTTP CONNECT proxy with Basic proxy authentication.
public enum TailnetURLSessionFactory {
    /// Returns the CFNetwork-compatible proxy dictionary for `status`, or `nil` if the proxy is not ready.
    public static func proxyDictionary(for status: TailnetStatus) -> [AnyHashable: Any]? {
        guard let (host, port) = status.proxyEndpoint, status.hasProxyCredentials else { return nil }
        return [
            "HTTPEnable": 1,
            "HTTPProxy": host,
            "HTTPPort": port,
            "HTTPSEnable": 1,
            "HTTPSProxy": host,
            "HTTPSPort": port,
            "ExceptionsList": ["localhost", "127.0.0.1", "::1", "*.local"],
        ]
    }

    /// Creates a `URLSession` routed through the embedded tsnet HTTP CONNECT proxy,
    /// handling Basic proxy auth both preemptively (Apple Network.ProxyConfiguration on iOS 17+/macOS 14+)
    /// and via `URLSessionTaskDelegate` 407 challenge handling.
    public static func makeSession(for status: TailnetStatus, timeout: TimeInterval = 60) -> URLSession? {
        guard let (host, port) = status.proxyEndpoint,
              let user = status.proxyUser, !user.isEmpty,
              let pass = status.proxyPass, !pass.isEmpty
        else { return nil }

        let config = URLSessionConfiguration.ephemeral
        config.timeoutIntervalForRequest = timeout
        config.httpShouldSetCookies = false

        #if canImport(Network)
        if let nwPort = NWEndpoint.Port(rawValue: UInt16(port)) {
            var proxyConfig = ProxyConfiguration(httpCONNECTProxy: NWEndpoint.hostPort(
                host: NWEndpoint.Host(host),
                port: nwPort
            ))
            proxyConfig.applyCredential(username: user, password: pass)
            config.proxyConfigurations = [proxyConfig]
        }
        #endif

        #if os(macOS) || os(iOS)
        if let dict = proxyDictionary(for: status) {
            config.connectionProxyDictionary = dict
        }
        #endif

        let delegate = TailnetProxyAuthDelegate(username: user, password: pass)
        return URLSession(configuration: config, delegate: delegate, delegateQueue: nil)
    }
}

/// Handles HTTP 407 proxy Basic authentication challenges for HTTP CONNECT tunnels.
final class TailnetProxyAuthDelegate: NSObject, URLSessionDelegate, URLSessionTaskDelegate, @unchecked Sendable {
    private let username: String
    private let password: String

    init(username: String, password: String) {
        self.username = username
        self.password = password
    }

    func urlSession(
        _ session: URLSession,
        didReceive challenge: URLAuthenticationChallenge,
        completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void
    ) {
        handle(challenge, completionHandler: completionHandler)
    }

    func urlSession(
        _ session: URLSession,
        task: URLSessionTask,
        didReceive challenge: URLAuthenticationChallenge,
        completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void
    ) {
        handle(challenge, completionHandler: completionHandler)
    }

    private func handle(
        _ challenge: URLAuthenticationChallenge,
        completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void
    ) {
        let space = challenge.protectionSpace
        let method = space.authenticationMethod
        if space.isProxy(),
           (method == NSURLAuthenticationMethodHTTPBasic || method == NSURLAuthenticationMethodDefault),
           challenge.previousFailureCount == 0 {
            let cred = URLCredential(user: username, password: password, persistence: .forSession)
            completionHandler(.useCredential, cred)
        } else {
            completionHandler(.performDefaultHandling, nil)
        }
    }
}

/// Dynamic URLSession provider: routes tailnet URLs through the embedded tsnet proxy when active,
/// and bypasses directly to `URLSession.shared` for loopback/devnode URLs or when tailnet is off.
public typealias SessionProvider = @Sendable (URL) -> URLSession

/// Thread-safe snapshot holder so background/actor transports can read the current proxy session
/// without hopping to `@MainActor`.
final class ActiveProxyBox: @unchecked Sendable {
    private let lock = NSLock()
    private var key: String?
    private var session: URLSession?

    func update(status: TailnetStatus) {
        let newKey: String? = (status.isRunning && status.hasProxyCredentials)
            ? "\(status.proxyAddr ?? "")|\(status.proxyUser ?? "")|\(status.proxyPass ?? "")"
            : nil
        let oldSession: URLSession? = lock.withLock {
            if newKey == key { return nil }
            let prev = session
            key = newKey
            session = newKey != nil ? TailnetURLSessionFactory.makeSession(for: status) : nil
            return prev
        }
        oldSession?.finishTasksAndInvalidate()
    }

    func session(for url: URL, fallback: URLSession = .shared) -> URLSession {
        guard TailnetRouting.shouldUseProxy(for: url) else { return fallback }
        return lock.withLock { session } ?? fallback
    }
}

/// What `TailnetController.revive` did.
public enum TailnetRevival: Equatable, Sendable {
    case alive, rebound, rejoined
    /// The app left the foreground during a probe; nothing more was done.
    case abandoned
}

/// Manages the lifecycle of the embedded tsnet node: join, status polling, stop, logout,
/// and dynamic `URLSession` routing. Drops the one-time auth key immediately after `start`.
@MainActor
@Observable
public final class TailnetController {
    public private(set) var status: TailnetStatus = .stopped
    public private(set) var activeConfig: TailnetConfig?
    public private(set) var lastError: String?

    public let bridge: TailnetBridge
    public var isEmbeddedAvailable: Bool { bridge.isEmbeddedAvailable }

    /// Called when a status read changes the state, e.g. when the node reaches `.running`.
    @ObservationIgnored public var onStatusChange: (@MainActor (TailnetStatus) -> Void)?
    @ObservationIgnored private var handle: Int64?
    @ObservationIgnored private var pollTask: Task<Void, Never>?
    @ObservationIgnored private let proxyBox = ActiveProxyBox()
    @ObservationIgnored private let pollIntervalNs: UInt64

    public init(bridge: TailnetBridge = EmbeddedTailnetBridge(), pollInterval: TimeInterval = 0.25) {
        self.bridge = bridge
        self.pollIntervalNs = UInt64(max(0.01, pollInterval) * 1_000_000_000)
    }

    /// Returns a `SessionProvider` that routes tailnet URLs through the embedded proxy when running,
    /// and bypasses loopback/devnode URLs to `URLSession.shared`.
    public nonisolated var sessionProvider: SessionProvider {
        let box = proxyBox
        return { url in box.session(for: url) }
    }

    /// Joins (or reconnects) the embedded tailnet. With no `authKey` the bridge starts an interactive login and
    /// reports `needsLogin` with `authURL` until the user signs in. A one-time `authKey` is passed once to `bridge.start`
    /// and immediately dropped from `activeConfig`.
    @discardableResult
    public func join(label: String, stateDir: URL, authKey: String? = nil, controlURL: String? = nil) -> Bool {
        stop()
        lastError = nil
        do {
            let config = try TailnetConfig(label: label, stateDir: stateDir, authKey: authKey, controlURL: controlURL)
            let h = try bridge.start(config: config)
            handle = h
            // Drop the one-time auth key immediately; never retain it in memory.
            activeConfig = config.droppingAuthKey()
            refreshStatusNow()
            startPolling(handle: h)
            return true
        } catch {
            lastError = (error as? LocalizedError)?.errorDescription ?? "\(error)"
            status = TailnetStatus(state: .error, error: lastError)
            proxyBox.update(status: status)
            return false
        }
    }

    /// Reads the latest status from the bridge immediately.
    public func refreshStatusNow() {
        guard let h = handle else {
            status = .stopped
            proxyBox.update(status: status)
            return
        }
        let s = bridge.status(handle: h)
        let changed = s.state != status.state
        status = s
        if let err = s.error, !err.isEmpty {
            lastError = err
        } else if s.isRunning {
            lastError = nil
        }
        proxyBox.update(status: s)
        if changed { onStatusChange?(s) }
    }

    /// The mockup viewer's proxy, tunnelling to `target` (the chief's host:port) alone; nil until the node runs.
    public func mockupProxy(target: String) -> TailnetMockupProxy? {
        guard let h = handle, status.isRunning else { return nil }
        do {
            return try bridge.mockupProxy(handle: h, target: target)
        } catch {
            lastError = (error as? LocalizedError)?.errorDescription ?? "\(error)"
            return nil
        }
    }

    /// Stops and starts the node again from `activeConfig`; false when there is none.
    @discardableResult
    public func rejoin() -> Bool {
        guard let c = activeConfig else { return false }
        return join(label: c.label, stateDir: c.stateDir, controlURL: c.controlURL)
    }

    /// Whether `base` gives any HTTP answer, a 401 included, within `timeout` through the node's proxy, the one the store dials.
    public func proxyAnswers(_ base: URL, timeout: TimeInterval = 0.75) async -> Bool {
        guard let session = TailnetURLSessionFactory.makeSession(for: status, timeout: timeout) else { return false }
        defer { session.invalidateAndCancel() }
        var req = URLRequest(url: base)
        req.httpMethod = "HEAD"
        return (try? await session.data(for: req))?.1 is HTTPURLResponse
    }

    /// Brings a running node back after the app was suspended, cheapest step first: a proxy that answers is kept; else the
    /// node's sockets are rebound and the proxy asked again; else the node rejoins. `proceed` false after a probe stops there.
    public func revive(probe: @MainActor () async -> Bool, proceed: @MainActor () -> Bool) async -> TailnetRevival {
        if await probe() { return .alive }
        guard proceed() else { return .abandoned }
        if let h = handle, (try? bridge.rebind(handle: h)) != nil {
            if await probe() { return .rebound }
            guard proceed() else { return .abandoned }
        }
        rejoin()
        return .rejoined
    }

    /// Stops the embedded tailnet node without logging out (keeps local state for fast rejoin).
    public func stop() {
        pollTask?.cancel()
        pollTask = nil
        if let h = handle {
            handle = nil
            try? bridge.stop(handle: h)
        }
        status = .stopped
        proxyBox.update(status: .stopped)
    }

    /// Logs out of the tailnet, stops the node, and optionally removes local state files.
    public func logout(removeStateDir: Bool = false) {
        pollTask?.cancel()
        pollTask = nil
        if let h = handle {
            handle = nil
            do {
                try bridge.logout(handle: h)
            } catch {
                lastError = (error as? LocalizedError)?.errorDescription ?? "\(error)"
            }
        }
        if removeStateDir, let dir = activeConfig?.stateDir {
            try? FileManager.default.removeItem(at: dir)
        }
        activeConfig = nil
        status = .stopped
        proxyBox.update(status: .stopped)
    }

    private func startPolling(handle h: Int64) {
        pollTask?.cancel()
        let interval = pollIntervalNs
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: interval)
                guard !Task.isCancelled, let self, self.handle == h else { return }
                self.refreshStatusNow()
                if self.status.state == .running || self.status.state == .stopped || self.status.state == .error {
                    return
                }
            }
        }
    }
}

/// In-memory test double for `TailnetBridge` covering start, status transitions, stop, and logout.
public final class MockTailnetBridge: TailnetBridge, @unchecked Sendable {
    private let lock = NSLock()
    private var nextHandle: Int64 = 0
    private var active: [Int64: TailnetStatus] = [:]

    public private(set) var startedConfigs: [TailnetConfig] = []
    public private(set) var stoppedHandles: [Int64] = []
    public private(set) var loggedOutHandles: [Int64] = []
    public private(set) var reboundHandles: [Int64] = []
    public var isEmbeddedAvailable: Bool
    public var startError: Error?
    public var initialStatusProvider: (@Sendable (TailnetConfig) -> TailnetStatus)?

    public init(
        isEmbeddedAvailable: Bool = true,
        initialStatusProvider: (@Sendable (TailnetConfig) -> TailnetStatus)? = nil
    ) {
        self.isEmbeddedAvailable = isEmbeddedAvailable
        self.initialStatusProvider = initialStatusProvider
    }

    public func start(config: TailnetConfig) throws -> Int64 {
        try TailnetHostname.validate(config.hostname)
        if let startError { throw startError }
        return lock.withLock {
            nextHandle += 1
            let h = nextHandle
            startedConfigs.append(config)
            let st = initialStatusProvider?(config) ?? TailnetStatus(
                state: .running,
                proxyAddr: "127.0.0.1:49152",
                proxyUser: "mockuser",
                proxyPass: "mockpass",
                selfDNS: "\(config.hostname).example.ts.net",
                selfIP: "100.64.0.42",
                nodeID: "nMock123",
                tailnet: "example.ts.net"
            )
            active[h] = st
            return h
        }
    }

    public func setStatus(_ status: TailnetStatus, for handle: Int64) {
        lock.withLock { active[handle] = status }
    }

    public func status(handle: Int64) -> TailnetStatus {
        lock.withLock { active[handle] ?? TailnetStatus(state: .stopped, error: "unknown handle") }
    }

    public func stop(handle: Int64) throws {
        lock.withLock {
            active.removeValue(forKey: handle)
            stoppedHandles.append(handle)
        }
    }

    public func logout(handle: Int64) throws {
        lock.withLock {
            active.removeValue(forKey: handle)
            loggedOutHandles.append(handle)
        }
    }

    public func rebind(handle: Int64) throws {
        lock.withLock { reboundHandles.append(handle) }
    }
}
