import XCTest
import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
#if canImport(Network)
import Network
#endif
@testable import OperatorCore

final class TailnetTests: XCTestCase {
    func testHostnameNormalizationAndValidation() throws {
        XCTAssertEqual(try TailnetHostname.normalize("iphone"), "human-iphone")
        XCTAssertEqual(try TailnetHostname.normalize("human-mac"), "human-mac")
        XCTAssertEqual(try TailnetHostname.normalize("  ipad-pro-2  "), "human-ipad-pro-2")
        XCTAssertEqual(TailnetHostname.label(from: "human-iphone"), "iphone")

        let maxLabel = String(repeating: "a", count: 57) // "human-" (6) + 57 = 63
        XCTAssertEqual(try TailnetHostname.normalize(maxLabel), "human-\(maxLabel)")
    }

    func testOpPrefixAndInvalidHostnamesRejected() {
        let forbidden = [
            "",
            "   ",
            "op",
            "op-chief",
            "op-mac",
            "OP-chief",
            "op-human",
            "human-",
            "-iphone",
            "iphone-",
            "human--mac",
            "human-mac-",
            "MyMac",
            "mac_1",
            "mac.local",
            String(repeating: "a", count: 58), // 6 + 58 = 64 > 63
        ]
        for bad in forbidden {
            XCTAssertThrowsError(try TailnetHostname.normalize(bad), "expected rejection for \(bad)") { err in
                guard case TailnetError.invalidHostname = err else {
                    return XCTFail("expected TailnetError.invalidHostname for \(bad), got \(err)")
                }
            }
        }
        XCTAssertThrowsError(try TailnetHostname.validate("iphone"))
        XCTAssertThrowsError(try TailnetHostname.validate("op-chief"))
    }

    func testAuthKeyDroppedAfterJoin() throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("op-tailnet-test-\(UUID().uuidString)")
        let cfg = try TailnetConfig(label: "mac", stateDir: dir, authKey: "example-one-time-key")
        XCTAssertEqual(cfg.hostname, "human-mac")
        XCTAssertEqual(cfg.label, "mac")
        XCTAssertEqual(cfg.authKey, "example-one-time-key")

        let dropped = cfg.droppingAuthKey()
        XCTAssertEqual(dropped.hostname, "human-mac")
        XCTAssertNil(dropped.authKey)
    }

    @MainActor
    func testControllerDropsAuthKeyAndRoutesDynamically() async throws {
        let bridge = MockTailnetBridge()
        let controller = TailnetController(bridge: bridge, pollInterval: 0.02)
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("op-tailnet-ctrl-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: dir) }

        let joined = controller.join(label: "iphone", stateDir: dir, authKey: "example-onetime-auth-key")
        XCTAssertTrue(joined)
        XCTAssertEqual(bridge.startedConfigs.count, 1)
        XCTAssertEqual(bridge.startedConfigs[0].hostname, "human-iphone")
        XCTAssertEqual(bridge.startedConfigs[0].authKey, "example-onetime-auth-key")

        // The controller must never retain the auth key after passing it to bridge.start.
        XCTAssertNil(controller.activeConfig?.authKey)
        XCTAssertEqual(controller.activeConfig?.hostname, "human-iphone")
        XCTAssertEqual(controller.status.state, .running)
        XCTAssertEqual(controller.status.selfIP, "100.64.0.42")

        // Dynamic session provider: *.ts.net uses the proxy session, loopback bypasses to URLSession.shared.
        let provider = controller.sessionProvider
        let chiefURL = URL(string: "https://op-chief.example.ts.net:8443/ws")!
        let loopbackURL = URL(string: "http://127.0.0.1:8443/ws")!
        let localhostURL = URL(string: "http://localhost:8443/ws")!

        XCTAssertFalse(provider(chiefURL) === URLSession.shared, "*.ts.net should route via embedded proxy session")
        XCTAssertTrue(provider(loopbackURL) === URLSession.shared, "127.0.0.1 must bypass embedded proxy")
        XCTAssertTrue(provider(localhostURL) === URLSession.shared, "localhost must bypass embedded proxy")

        // Stop tears down proxy routing.
        controller.stop()
        XCTAssertEqual(controller.status.state, .stopped)
        XCTAssertEqual(bridge.stoppedHandles, [1])
        XCTAssertTrue(provider(chiefURL) === URLSession.shared, "stopped tailnet should fall back to shared session")
    }

    @MainActor
    func testControllerPollingAndLogoutLifecycle() async throws {
        let bridge = MockTailnetBridge { _ in
            TailnetStatus(state: .starting, proxyAddr: "127.0.0.1:49153", proxyUser: "u", proxyPass: "p")
        }
        let controller = TailnetController(bridge: bridge, pollInterval: 0.02)
        let seen = StateLog()
        let running = expectation(description: "polling reports running")
        controller.onStatusChange = { st in
            seen.states.append(st.state)
            if st.isRunning { running.fulfill() }
        }
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("op-tailnet-logout-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)

        XCTAssertTrue(controller.join(label: "mac", stateDir: dir, authKey: nil))
        XCTAssertEqual(controller.status.state, .starting)

        // Transition mock bridge to running and verify polling picks it up.
        bridge.setStatus(
            TailnetStatus(
                state: .running,
                proxyAddr: "127.0.0.1:49153",
                proxyUser: "u",
                proxyPass: "p",
                selfDNS: "human-mac.example.ts.net",
                selfIP: "100.64.1.9",
                nodeID: "nNode9",
                tailnet: "example.ts.net"
            ),
            for: 1
        )
        await fulfillment(of: [running], timeout: 5)
        XCTAssertEqual(controller.status.state, .running)
        XCTAssertEqual(controller.status.selfDNS, "human-mac.example.ts.net")
        XCTAssertEqual(seen.states, [.starting, .running])

        controller.logout(removeStateDir: true)
        XCTAssertEqual(bridge.loggedOutHandles, [1])
        XCTAssertEqual(controller.status.state, .stopped)
        XCTAssertNil(controller.activeConfig)
        XCTAssertFalse(FileManager.default.fileExists(atPath: dir.path))
    }

    @MainActor
    func testReviveRebindsBeforeRejoining() async throws {
        let bridge = MockTailnetBridge()
        let controller = TailnetController(bridge: bridge)
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("op-tailnet-revive-\(UUID().uuidString)")
        XCTAssertTrue(controller.join(label: "iphone", stateDir: dir, controlURL: "https://control.example.com"))
        var answers: [Bool] = []
        func revive(_ a: [Bool]) async -> TailnetRevival {
            answers = a
            return await controller.revive(probe: { answers.removeFirst() }, proceed: { true })
        }

        let alive = await revive([true])
        XCTAssertEqual(alive, .alive)
        XCTAssertEqual(bridge.reboundHandles, [])

        let rebound = await revive([false, true])
        XCTAssertEqual(rebound, .rebound)
        XCTAssertEqual(bridge.reboundHandles, [1])
        XCTAssertEqual(bridge.startedConfigs.count, 1)
        XCTAssertEqual(bridge.stoppedHandles, [])

        let rejoined = await revive([false, false])
        XCTAssertEqual(rejoined, .rejoined)
        XCTAssertEqual(bridge.reboundHandles, [1, 1])
        XCTAssertEqual(bridge.stoppedHandles, [1])
        XCTAssertEqual(bridge.startedConfigs.map(\.hostname), ["human-iphone", "human-iphone"])
        XCTAssertEqual(bridge.startedConfigs.last?.stateDir, dir)
        XCTAssertEqual(bridge.startedConfigs.last?.controlURL, "https://control.example.com")
        XCTAssertTrue(controller.status.isRunning)

        #if canImport(Network)
        let base = URL(string: "http://chief.example.ts.net/")!
        func proxy(at addr: String) {
            bridge.setStatus(TailnetStatus(state: .running, proxyAddr: addr, proxyUser: "u", proxyPass: "p"), for: 2)
            controller.refreshStatusNow()
        }
        proxy(at: "127.0.0.1:1")
        let deadAnswers = await controller.proxyAnswers(base)
        XCTAssertFalse(deadAnswers)
        let responder = try AnsweringProxy()
        defer { responder.stop() }
        let port = try await responder.start()
        proxy(at: "127.0.0.1:\(port)")
        let liveAnswers = await controller.proxyAnswers(base)
        XCTAssertTrue(liveAnswers)
        #endif
    }

    func testLoopbackBypassVsTailnetRouting() {
        // Must bypass proxy (direct)
        let directURLs = [
            "http://127.0.0.1:8443",
            "http://127.0.0.1:8443/ws",
            "http://127.0.1.1:8080",
            "http://localhost:8443",
            "http://dev.localhost:8443",
            "http://[::1]:8443",
            "http://192.168.1.50:8443",
            "http://10.0.0.5:8443",
            "http://devbox.local:8443",
            "https://example.com",
            "http://100.63.255.255:8443",
            "http://100.128.0.1:8443",
        ]
        for raw in directURLs {
            let u = URL(string: raw)!
            XCTAssertFalse(TailnetRouting.shouldUseProxy(for: u), "expected direct bypass for \(raw)")
        }

        // Must route through embedded tsnet proxy
        let tailnetURLs = [
            "https://op-chief.tail1234.ts.net:8443",
            "wss://op-chief.tail1234.ts.net:8443/ws",
            "https://OP-CHIEF.TAIL1234.TS.NET:8443/app/pair",
            "https://100.64.0.1:8443",
            "https://100.100.100.100:8443",
            "https://100.127.255.254:8443",
            "https://[fd7a:115c:a1e0::1]:8443",
        ]
        for raw in tailnetURLs {
            let u = URL(string: raw)!
            XCTAssertTrue(TailnetRouting.shouldUseProxy(for: u), "expected proxy routing for \(raw)")
        }
    }

    func testProxyDictionaryAndStatusParsing() throws {
        let json = """
        {
          "state": "running",
          "proxy_addr": "127.0.0.1:54321",
          "proxy_user": "userhex",
          "proxy_pass": "passhex",
          "self_dns": "human-iphone.tail.ts.net",
          "self_ip": "100.64.0.7",
          "node_id": "n12345",
          "tailnet": "tail.ts.net"
        }
        """
        let status = try JSONDecoder().decode(TailnetStatus.self, from: Data(json.utf8))
        XCTAssertTrue(status.isRunning)
        XCTAssertTrue(status.hasProxyCredentials)
        XCTAssertEqual(status.proxyEndpoint?.host, "127.0.0.1")
        XCTAssertEqual(status.proxyEndpoint?.port, 54321)

        let dict = try XCTUnwrap(TailnetURLSessionFactory.proxyDictionary(for: status))
        XCTAssertEqual(dict["HTTPProxy"] as? String, "127.0.0.1")
        XCTAssertEqual(dict["HTTPPort"] as? Int, 54321)
        XCTAssertEqual(dict["HTTPSProxy"] as? String, "127.0.0.1")
        XCTAssertEqual(dict["HTTPSPort"] as? Int, 54321)
        XCTAssertNotNil(TailnetURLSessionFactory.makeSession(for: status))
    }

    func testUnlinkedEmbeddedBridgeDegradesGracefully() throws {
        let bridge = EmbeddedTailnetBridge(symbols: nil)
        XCTAssertFalse(bridge.isEmbeddedAvailable)
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("op-unlinked-\(UUID().uuidString)")
        let cfg = try TailnetConfig(label: "mac", stateDir: dir)
        XCTAssertThrowsError(try bridge.start(config: cfg)) { err in
            guard case TailnetError.notLinked = err else {
                return XCTFail("expected TailnetError.notLinked, got \(err)")
            }
        }
        XCTAssertEqual(bridge.status(handle: 1).state, .stopped)
    }

    func testEmbeddedBridgeDecodesNeedsLoginWithAuthURL() throws {
        let symbols = TailnetCSymbols(
            start: { _, _, key, _ in
                let emptyKey = key.map { String(cString: $0).isEmpty } ?? true
                return strdup(emptyKey ? #"{"handle":7}"# : #"{"error":"unexpected key"}"#)
            },
            status: { _ in
                strdup(#"{"state":"needs_login","proxy_addr":"127.0.0.1:49160","auth_url":"https://login.tailscale.com/a/abc123"}"#)
            },
            stop: { _ in strdup(#"{"ok":true}"#) },
            logout: { _ in strdup(#"{"ok":true}"#) },
            free: { ptr in free(ptr) }
        )
        let bridge = EmbeddedTailnetBridge(symbols: symbols)
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("op-login-\(UUID().uuidString)")
        let handle = try bridge.start(config: TailnetConfig(label: "mac", stateDir: dir))
        XCTAssertEqual(handle, 7)

        let status = bridge.status(handle: handle)
        XCTAssertEqual(status.state, .needsLogin)
        XCTAssertNil(status.error)
        XCTAssertEqual(status.authURL, "https://login.tailscale.com/a/abc123")
        XCTAssertEqual(status.loginURL?.absoluteString, "https://login.tailscale.com/a/abc123")
    }

    func testStatusDecodesDiscoveredChiefURL() throws {
        let json = #"{"state":"running","self_dns":"human-mac.example.ts.net","discovered_chief_url":"https://chief-a.example.ts.net:8443/"}"#
        let status = try JSONDecoder().decode(TailnetStatus.self, from: Data(json.utf8))
        XCTAssertEqual(status.discoveredChiefURL, "https://chief-a.example.ts.net:8443/")
        XCTAssertEqual(status.discoveredChief?.host, "chief-a.example.ts.net")
        XCTAssertEqual(status.discoveredChief?.port, 8443)
    }

    @MainActor
    func testControllerInteractiveSignInWithoutAuthKey() async throws {
        let bridge = MockTailnetBridge { _ in
            TailnetStatus(state: .needsLogin, proxyAddr: "127.0.0.1:49161", proxyUser: "u", proxyPass: "p",
                          authURL: "https://login.tailscale.com/a/abc123")
        }
        let controller = TailnetController(bridge: bridge, pollInterval: 0.02)
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("op-interactive-\(UUID().uuidString)")

        XCTAssertTrue(controller.join(label: "mac", stateDir: dir, authKey: "   "))
        XCTAssertNil(bridge.startedConfigs[0].authKey)
        XCTAssertEqual(controller.status.state, .needsLogin)
        XCTAssertEqual(controller.status.loginURL?.absoluteString, "https://login.tailscale.com/a/abc123")
        XCTAssertNil(controller.lastError)

        bridge.setStatus(
            TailnetStatus(state: .running, proxyAddr: "127.0.0.1:49161", proxyUser: "u", proxyPass: "p",
                          selfDNS: "human-mac.example.ts.net", selfIP: "100.64.1.10"),
            for: 1
        )
        let deadline = Date().addingTimeInterval(5)
        while controller.status.state != .running, Date() < deadline {
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTAssertEqual(controller.status.state, .running)
        XCTAssertNil(controller.status.loginURL)
        XCTAssertNil(controller.lastError)
        XCTAssertEqual(controller.sessionProvider(URL(string: "https://op-chief.example.ts.net")!) === URLSession.shared, false)
    }

    func testPageCredentialTailnetDirectHasNoCookieAndBuildsWSS() {
        let base = URL(string: "https://op-chief.tail1234.ts.net:8443")!
        let cred = PageCredential.tailnetDirect(base: base)
        XCTAssertNil(cred.endpoint.cookie)
        XCTAssertEqual(cred.endpoint.base, base)
        XCTAssertEqual(cred.endpoint.socketURL?.absoluteString, "wss://op-chief.tail1234.ts.net:8443/ws")
        XCTAssertEqual(cred.endpoint.origin, "https://op-chief.tail1234.ts.net:8443")
    }
}

@MainActor
private final class StateLog {
    var states: [TailnetState] = []
}

#if canImport(Network)
/// A loopback stand-in for the node's proxy: answers every request head, `CONNECT` included, with an empty 200.
private final class AnsweringProxy: @unchecked Sendable {
    private let listener: NWListener
    private let queue = DispatchQueue(label: "answering-proxy")

    init() throws {
        let params = NWParameters.tcp
        params.requiredLocalEndpoint = .hostPort(host: "127.0.0.1", port: .any)
        listener = try NWListener(using: params)
    }

    func start() async throws -> UInt16 {
        try await withCheckedThrowingContinuation { (cont: CheckedContinuation<UInt16, Error>) in
            listener.stateUpdateHandler = { [listener] state in
                switch state {
                case .ready: listener.stateUpdateHandler = nil; cont.resume(returning: listener.port?.rawValue ?? 0)
                case .failed(let err): listener.stateUpdateHandler = nil; cont.resume(throwing: err)
                default: break
                }
            }
            listener.newConnectionHandler = { [queue] conn in
                conn.start(queue: queue)
                Self.answer(conn, pending: Data())
            }
            listener.start(queue: queue)
        }
    }

    func stop() { listener.cancel() }

    private static func answer(_ conn: NWConnection, pending: Data) {
        conn.receive(minimumIncompleteLength: 1, maximumLength: 65536) { data, _, done, err in
            var buf = pending + (data ?? Data())
            while let end = buf.range(of: Data("\r\n\r\n".utf8)) {
                buf = Data(buf[end.upperBound...])
                conn.send(content: Data("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n".utf8), completion: .idempotent)
            }
            if done || err != nil { conn.cancel(); return }
            answer(conn, pending: buf)
        }
    }
}
#endif
