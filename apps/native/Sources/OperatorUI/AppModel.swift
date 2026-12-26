#if canImport(SwiftUI)
import Foundation
import Observation
import os
import SwiftUI
import OperatorCore

/// What the app connects to. Persisted in UserDefaults; the optional dev key cookie in the Keychain.
public enum Source: Equatable, Sendable {
    case demo
    /// The chief's tailnet HTTPS page reached directly over embedded tsnet (`tag:op-human`, no cookie/device header).
    case tailnet(URL)
    /// A dev page signed in with its key link (`op_page` cookie).
    case page(PageEndpoint)
}

/// The app's top model: which mesh, the live store, the lock, and what is selected.
@MainActor
@Observable
public final class AppModel {
    public private(set) var source: Source
    public private(set) var store: MeshStore
    public var selection: SessionRef?
    /// The session last sent to the web workspace; Next and Previous step from it. nil outside the web workspace.
    public var webFocused: SessionRef?
    #if os(macOS)
    /// The mounted main web workspace, and the Dock Back from a solo window that waits on it.
    @ObservationIgnored weak var mainWeb: WebHandle?
    @ObservationIgnored var dock: PendingDock?
    /// Where a dragged-out pane landed, until its window takes it.
    var drops: [PaneRef: DropPoint] = [:]
    #endif
    public var showSettings = false
    public let notifier = Notifier()
    private let network = NetworkWatch()
    public let lock: AppLock
    /// The terminal font size, from Settings.
    public let display = DisplaySettings()
    /// Voice Mode; it outlives its view and the lock.
    public let voice = VoiceModeController()
    public let tailnet: TailnetController

    private let authenticator: LocalAuthenticator
    /// The app stopped a running tailnet on going to the background, so it rejoins on return; a stop from Settings stays.
    @ObservationIgnored private var stoppedForBackground = false
    @ObservationIgnored private var phase: ScenePhase = .active

    public init(source: Source? = nil, tailnet: TailnetController? = nil) {
        let s: Source = Self.demoFixture ? .demo : (source ?? Prefs.load())
        self.source = s
        let tn = tailnet ?? TailnetController()
        self.tailnet = tn
        let a = LocalAuthenticator()
        self.authenticator = a
        self.lock = AppLock(authenticator: a, idleTimeout: Prefs.idleTimeout)
        self.store = MeshStore(connector: MockConnector(page: MockPage())) // replaced in activate
        lock.onLock = { a.invalidate() }
        lock.isArmed = LockPolicy.appliesHere(enabled: lockEnabled)
        if let savedLabel = Prefs.tailnetLabel, tn.isEmbeddedAvailable {
            _ = tn.join(label: savedLabel, stateDir: Self.defaultTailnetStateDir)
        }
        voice.connector = { [weak self] in self?.store.connector }
        activate(s)
        // A store that dialled before the tailnet ran was refused or lost, or still waits on that dial. stop() drops
        // that dial's outcome, so a late 401 cannot strand the new one.
        // A start that ends in an error or a login still dials, so the store shows why rather than waiting.
        tn.onStatusChange = { [weak self] st in
            guard let self, self.dialsThroughTailnet else { return }
            if st.isRunning, self.store.connection != .live {
                self.store.stop()
                self.store.start()
            } else {
                self.startStore()
            }
        }
        notifier.start { [weak self] ref in self?.selection = ref }
        notifier.onLive = { [weak self] in self?.registerPush() }
        #if os(iOS)
        PushRegistration.shared.onToken = { [weak self] in self?.registerPush() }
        #endif
        network.onBack = { [weak self] in self?.retryNow() }
        network.start()
        #if DEBUG
        if Self.demoFixture {
            Task { [weak self] in
                let page = await MockPage.demo()
                guard let self else { return }
                self.store.stop()
                let demo = "op.demo"
                UserDefaults.standard.removePersistentDomain(forName: demo)
                self.store = MeshStore(connector: MockConnector(page: page), defaults: UserDefaults(suiteName: demo) ?? .standard)
                self.store.start()
            }
        }
        // A Mac worker starts the app on a dev node without Settings; a debug build only.
        if let link = ProcessInfo.processInfo.environment["OP_APP_DEV_LINK"], !link.isEmpty {
            Task { [weak self] in
                do {
                    let e = try await PageSignIn.signIn(keyLink: link)
                    self?.use(.page(e))
                } catch {
                    self?.store.lastError = "OP_APP_DEV_LINK: \(error.localizedDescription)"
                }
            }
        }
        #endif
    }

    /// OP_APP_DEMO=1 in a debug build: the demo mesh, not saved, for UI tests that need no node.
    #if DEBUG
    private static let demoFixture = ProcessInfo.processInfo.environment["OP_APP_DEMO"] == "1"
    #else
    private static let demoFixture = false
    #endif

    /// Settings, Lock, Require Touch ID / Face ID. Off by default.
    public var lockEnabled: Bool = Prefs.lockEnabled {
        didSet {
            Prefs.lockEnabled = lockEnabled
            let on = LockPolicy.appliesHere(enabled: lockEnabled)
            if on && !lock.isArmed { lock.lock() } // an unlock from before it was off does not carry over
            lock.isArmed = on
        }
    }

    /// The demo holds nothing worth a lock; with App Lock on (`LockPolicy`), a real mesh shows nothing until
    /// the owner unlocks (D3).
    public var needsLock: Bool { source != .demo && LockPolicy.appliesHere(enabled: lockEnabled) }

    /// Where the page loads from: the connected page, or nil when not connected.
    public var workspaceBase: URL? {
        switch source {
        case .demo: return nil
        case .tailnet(let url): return url
        case .page(let e): return e.base
        }
    }

    /// The viewer's proxy for `base`: the bridge's chief-only tunnel when the page is on the tailnet, nil for a
    /// loopback or LAN dev page (direct). `.failure` when the page needs the tailnet and it is not up.
    public func mockupProxy(for base: URL) -> Result<TailnetMockupProxy?, MockupProxyUnavailable> {
        guard TailnetRouting.shouldUseProxy(for: base) else { return .success(nil) }
        guard let host = base.host, !host.isEmpty else { return .failure(MockupProxyUnavailable(reason: "the page has no host")) }
        let port = base.port ?? (base.scheme?.lowercased() == "http" ? 80 : 443)
        guard let p = tailnet.mockupProxy(target: "\(host):\(port)") else {
            return .failure(MockupProxyUnavailable(reason: tailnet.lastError ?? "the tailnet is not connected"))
        }
        return .success(p)
    }

    /// The page URL an ask's fallback opens, and where Connection points by default.
    public var pageBase: URL? {
        switch source {
        case .demo: return Prefs.chiefURL
        case .tailnet(let url): return url
        case .page(let e): return e.base
        }
    }

    public func use(_ s: Source) {
        Prefs.save(s)
        store.stop()
        selection = nil
        activate(s)
    }

    /// Local-only state directory for the embedded tsnet node (never backed up to iCloud).
    public static var defaultTailnetStateDir: URL {
        let appSupport = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            ?? FileManager.default.temporaryDirectory
        var dir = appSupport.appendingPathComponent("Operator/tsnet", isDirectory: true)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try? dir.setResourceValues(values)
        return dir
    }

    /// Joins the embedded tailnet: interactive Tailscale sign-in with no key, or a one-time `tag:op-human` auth key (never stored).
    @discardableResult
    public func joinTailnet(label: String, authKey: String?) -> Bool {
        let ok = tailnet.join(label: label, stateDir: Self.defaultTailnetStateDir, authKey: authKey)
        if ok, let normalizedLabel = tailnet.activeConfig?.label {
            Prefs.tailnetLabel = normalizedLabel
        }
        return ok
    }

    /// Logs out of the embedded tailnet and deletes its local state directory. The chief is told to drop this
    /// device's push first, while the tailnet still carries the request.
    public func forgetTailnet() {
        #if os(iOS)
        var chief: URL?
        if case .tailnet(let base) = source { chief = base } else { chief = Prefs.chiefURL } // Disconnect keeps the chief in the preference
        if let base = chief, tailnet.status.isRunning {
            let session = tailnet.sessionProvider(base)
            Task { [weak self] in
                _ = try? await session.data(for: PushRequest.remove(base: base))
                self?.finishForget()
            }
            return
        }
        #endif
        finishForget()
    }

    private func finishForget() {
        tailnet.logout(removeStateDir: true)
        Prefs.tailnetLabel = nil
        if case .tailnet = source { use(.demo) }
    }

    /// Sends this device's push token to the chief, once the page is live over the tailnet and iOS has given one.
    private func registerPush() {
        #if os(iOS)
        guard case .tailnet(let base) = source, store.connection == .live, let token = PushRegistration.shared.token else { return }
        let request = PushRequest.register(base: base, token: token, env: PushRegistration.env)
        let session = tailnet.sessionProvider(base)
        Task {
            let log = Logger(subsystem: "com.barelyworkingcode.operator", category: "push")
            do {
                let (_, response) = try await session.data(for: request)
                if let code = (response as? HTTPURLResponse)?.statusCode, !(200..<300).contains(code) {
                    log.error("push registration refused: HTTP \(code, privacy: .public)")
                    PushRegistration.shared.status = "refused: HTTP \(code)"
                } else {
                    PushRegistration.shared.status = "registered (\(PushRegistration.env))"
                }
            } catch {
                log.error("push registration failed: \(error.localizedDescription, privacy: .public)")
                PushRegistration.shared.status = "failed: \(error.localizedDescription)"
            }
        }
        #endif
    }

    private func activate(_ s: Source) {
        source = s
        let provider = tailnet.sessionProvider
        switch s {
        case .demo:
            store = MeshStore(connector: MockConnector(page: MockPage()))
        case .tailnet(let base):
            store = MeshStore(connector: WebSocketConnector(credential: .tailnetDirect(base: base), sessionProvider: provider))
        case .page(let e):
            store = MeshStore(connector: WebSocketConnector(credential: .devCookie(e), sessionProvider: provider))
        }
        startStore()
    }

    /// The page is reached through the embedded tailnet's proxy.
    private var dialsThroughTailnet: Bool {
        guard source != .demo, let base = pageBase else { return false }
        return TailnetRouting.shouldUseProxy(for: base)
    }

    /// Waits while the tailnet starts: a dial then would bypass the proxy. Reaching `.running` starts the store.
    private func startStore() {
        if dialsThroughTailnet, tailnet.status.state == .starting { return }
        store.start()
    }

    /// iOS suspends the socket in the background anyway, so drop it and read everything again on return.
    /// A Mac app keeps running behind other windows and keeps notifying (D6). Either way the closed time
    /// counts toward the lock.
    /// A lost connection tries again now; a refused credential waits for Settings, Connection.
    public func retryNow() {
        guard case .lost = store.connection, !store.credentialRefused else { return }
        store.start()
    }

    /// A running node stays up in the background, so a quick switch keeps the web view; iOS may reclaim its sockets in a long
    /// one, so on return a proxy that does not answer is rebound, then rejoins if it still does not. A node still starting stops
    /// there and rejoins on return.
    /// `.inactive` (Face ID, Control Center) leaves both up.
    public func scene(_ phase: ScenePhase) {
        let active = phase == .active
        if active { lock.foregrounded() } else { lock.backgrounded() }
        if active { Task { await notifier.refreshStatus() } } // the owner may have allowed it in System Settings
        #if os(iOS)
        self.phase = phase
        switch phase {
        case .active:
            notifier.reset()
            UIApplication.shared.registerForRemoteNotifications() // a failed launch request or a retired token is asked again
            if stoppedForBackground {
                stoppedForBackground = false
                tailnet.rejoin()
                startStore()
            } else if tailnet.status.isRunning, dialsThroughTailnet, let base = pageBase {
                Task { [weak self] in
                    guard let self else { return }
                    let revived = await self.tailnet.revive(probe: { await self.tailnet.proxyAnswers(base) },
                                                            proceed: { self.phase == .active }) // backgrounded again while a probe ran
                    guard revived != .abandoned else { return }
                    self.startStore()
                }
            } else {
                startStore()
            }
        case .background:
            guard !voice.active else { break } // Voice Mode keeps the socket and tailnet for a locked screen
            store.stop()
            if tailnet.status.state == .starting { // a pending login goes through Safari: left up
                tailnet.stop()
                stoppedForBackground = true
            }
        default:
            break
        }
        #endif
    }

    /// The sessions in topic order, the order of ⌘1 to ⌘9 and of Next and Previous Session.
    public var listOrder: [(ref: SessionRef, row: SessionRow)] {
        store.groupsByTopic().flatMap(\.sessions)
    }

    /// ⌘1 to ⌘9: the nth session of the list.
    public func open(sessionAt i: Int) {
        let list = listOrder
        guard list.indices.contains(i) else { return }
        selection = list[i].ref
    }

    /// ⌃. and ⌃, step through the sessions in list order, as the page's step keys do.
    public func step(_ by: Int) {
        let refs = listOrder.map(\.ref)
        guard !refs.isEmpty else { return }
        if let cur = selection ?? webFocused, let i = refs.firstIndex(of: cur) {
            selection = refs[min(max(i + by, 0), refs.count - 1)]
        } else {
            selection = by > 0 ? refs.first : refs.last
        }
    }

    /// `opapp://s/<node>/<session>`, or the page's own `<base>/#s=<node>/<session>` (Pushover links carry it).
    public func open(_ url: URL) {
        if url.scheme == "opapp", url.host == "voice" {
            voice.open()
        } else if url.scheme == "opapp", url.host == "s" {
            selection = SessionRef(path: String(url.path.dropFirst()))
        } else if let f = url.fragment, f.hasPrefix("s=") {
            selection = SessionRef(path: String(f.dropFirst(2)))
        }
    }
}

/// What the app keeps in UserDefaults (and the cookie in the Keychain).
enum Prefs {
    static let baseKey = "page.base"
    static let modeKey = "page.mode"
    static let chiefURLKey = "tailnet.chiefURL"
    /// Minutes idle or closed before the app locks; set in Settings.
    static let idleKey = "lock.idleMinutes"
    static let lockEnabledKey = "lock.enabled"
    static let appearanceKey = "appearance"
    /// iOS only: the native shell in place of the page. Off by default.
    static let nativeShellKey = "native.shell"
    static let tailnetLabelKey = "tailnet.label"
    /// The project Voice Mode talks to; empty is the chief's choice.
    static let voiceProjectKey = "voice.project"

    static var chiefURL: URL? {
        get { UserDefaults.standard.string(forKey: chiefURLKey).flatMap(URL.init(string:)) }
        set {
            if let v = newValue {
                UserDefaults.standard.set(v.absoluteString, forKey: chiefURLKey)
            } else {
                UserDefaults.standard.removeObject(forKey: chiefURLKey)
            }
        }
    }

    static var tailnetLabel: String? {
        get { UserDefaults.standard.string(forKey: tailnetLabelKey) }
        set {
            if let v = newValue, !v.isEmpty {
                UserDefaults.standard.set(v, forKey: tailnetLabelKey)
            } else {
                UserDefaults.standard.removeObject(forKey: tailnetLabelKey)
            }
        }
    }

    static var lockEnabled: Bool {
        get { UserDefaults.standard.bool(forKey: lockEnabledKey) }
        set { UserDefaults.standard.set(newValue, forKey: lockEnabledKey) }
    }

    static var idleTimeout: TimeInterval {
        let m = UserDefaults.standard.double(forKey: idleKey)
        return m > 0 ? m * 60 : AppLock.defaultIdleTimeout
    }

    static func load() -> Source {
        let d = UserDefaults.standard
        if d.string(forKey: modeKey) == "tailnet", let u = chiefURL {
            return .tailnet(u)
        }
        guard let s = d.string(forKey: baseKey), let base = URL(string: s) else { return .demo }
        return .page(PageEndpoint(base: base, cookie: Keychain.readCookie(account: base.absoluteString)))
    }

    static func save(_ s: Source) {
        let d = UserDefaults.standard
        if case .page(let e) = s, e.base.absoluteString == d.string(forKey: baseKey) {
            // the same page signed in again: the new cookie replaces the old below
        } else if let old = d.string(forKey: baseKey) {
            try? Keychain.delete(account: old)
            d.removeObject(forKey: baseKey)
        }
        d.removeObject(forKey: modeKey)
        switch s {
        case .demo:
            break
        case .tailnet(let u):
            d.set("tailnet", forKey: modeKey)
            chiefURL = u
        case .page(let e):
            d.set(e.base.absoluteString, forKey: baseKey)
            if let c = e.cookie { Keychain.writeCookie(c, account: e.base.absoluteString) }
        }
    }
}

public struct MockupProxyUnavailable: Error, Equatable {
    public var reason: String
}
#endif
