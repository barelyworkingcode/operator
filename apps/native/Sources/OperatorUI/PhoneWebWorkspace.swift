#if os(iOS) && canImport(SwiftUI) && canImport(WebKit)
import SwiftUI
import WebKit
import Network
import UIKit
import OperatorCore

/// The iPhone and iPad web workspace: the chief's own page in one `WKWebView`, signed in already. On the tailnet every
/// request leaves through the bridge's chief-only CONNECT proxy; a dev page gets the app's `op_page` cookie.
/// Navigation stays on the chief's origin. The page sees `opHost` version 1 with `voice` and `pulse`, so it draws its own terminals and chat; of its
/// posts the phone acts only on `composer`, `voice`, `openSettings` and `openVoice`.
struct PhoneWebWorkspace: View {
    @Environment(AppModel.self) private var model
    @State private var handle = PhoneWebHandle()
    @State private var resolved: ResolvedProxy?
    @Environment(\.verticalSizeClass) private var vSize
    @Environment(\.colorScheme) private var scheme
    @State private var size = CGSize.zero
    @State private var trailingInset = 0.0
    @State private var keyboard = false
    @AppStorage(Prefs.nativeShellKey) private var nativeShell = false

    private struct ResolvedProxy {
        let base: URL
        let result: Result<TailnetMockupProxy?, MockupProxyUnavailable>
    }

    var body: some View {
        content
            .overlay { if rail && !handle.composer.sheet { railView.environment(\.colorScheme, overlayScheme) } }
            .overlay(alignment: .trailing) { if !rail && !keyboard { switchButton.padding(.trailing, 8).environment(\.colorScheme, overlayScheme) } }
            .background { // measured past the keyboard, so a portrait phone typing never reads as wider than tall
                Color.clear.onGeometryChange(for: CGSize.self) { $0.size } action: { size = $0 }
                    .onGeometryChange(for: Double.self) { $0.safeAreaInsets.trailing } action: { trailingInset = $0 }
                    .ignoresSafeArea(.keyboard)
            }
            .task(id: proxyKey) {
                guard let base = model.workspaceBase else { resolved = nil; return }
                if TailnetRouting.shouldUseProxy(for: base), model.tailnet.status.state == .starting { resolved = nil; return }
                resolved = ResolvedProxy(base: base, result: model.mockupProxy(for: base))
            }
            .onChange(of: model.selection) { consumeSelection() }
            .onChange(of: handle.loaded) {
                consumeSelection()
                if handle.loaded { handle.rail(rail) } // a new page load starts without the marker
            }
            .onChange(of: rail) { handle.rail(rail) }
            .onChange(of: handle.settingsRequested) {
                if handle.settingsRequested { model.showSettings = true; handle.settingsRequested = false }
            }
            .onChange(of: handle.voiceRequested) {
                guard let ref = handle.voiceRequested else { return }
                handle.voiceRequested = nil
                handle.voice.stopAll() // the page's dictation would hold the audio session Voice Mode needs
                model.voice.open(session: ref)
            }
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillShowNotification)) { _ in keyboard = true }
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillHideNotification)) { _ in keyboard = false }
    }

    /// A phone in landscape, or with a trailing safe-area strip, with the page up: Back, Settings, the mic or Send, and Attach sit in that strip, under the thumb.
    private var rail: Bool {
        guard WebHostPolicy.showsRail(compactHeight: vSize == .compact, phone: UIDevice.current.userInterfaceIdiom == .phone,
                                      width: size.width, height: size.height, trailingInset: trailingInset),
              let base = model.workspaceBase, let resolved, resolved.base == base,
              case .success = resolved.result else { return false }
        return true
    }

    private var railView: some View {
        VStack(spacing: 12) { // Back on top, the rest centred in the thumb's arc; with the keyboard up they sit right above it
            let b = WebHostPolicy.railButtons(handle.composer, keyboard: keyboard)
            if b.back { hostButton("Back", "chevron.left", id: "rail.back") { handle.compose("back") } }
            Spacer()
            if !keyboard { switchButton }
            if b.settings && !keyboard && size.height > size.width { modeCapsule }
            if b.settings { settingsButton }
            switch b.primary {
            case .mic: micButton
            case .send: hostButton("Send", "arrow.up", id: "rail.send") { handle.compose("send") }
            case .none: EmptyView()
            }
            if b.attach { hostButton("Attach", "plus", id: "rail.attach") { handle.compose("attach") } }
            if !keyboard { Spacer() }
        }
        // a portrait strip (a foldable's cover screen) draws the clock and Wi-Fi at its top, which no top inset reports
        .padding(.top, !keyboard && size.height > size.width ? 180 : 12)
        .padding(.bottom, 12)
        .frame(width: max(trailingInset, 44)) // centred in the whole strip, measured outside the ignored safe area
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .trailing)
        .ignoresSafeArea(.container, edges: .trailing)
    }

    /// The cover screen has no room for the page's mode tabs, so they sit above Settings in the rail.
    private var modeCapsule: some View {
        VStack(spacing: 0) {
            modeButton(.pulse, "Pulse", "waveform.path.ecg")
            modeButton(.workspace, "Workspace", "square.grid.2x2")
            modeButton(.triage, "Triage", "tray.full")
            modeButton(.mesh, "Mesh", "point.3.connected.trianglepath.dotted")
        }
        .background(.ultraThinMaterial, in: Capsule())
    }

    private func modeButton(_ mode: RailMode, _ label: String, _ symbol: String) -> some View {
        let active = handle.composer.mode == mode
        return Button { handle.compose(mode.rawValue) } label: {
            Image(systemName: symbol)
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(active ? Color.accentColor : Color.primary)
                .frame(width: 44, height: 44)
                .background(active ? Color.accentColor.opacity(0.2) : .clear, in: Circle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
        .accessibilityIdentifier("rail.mode.\(mode.rawValue)")
        .accessibilityAddTraits(active ? .isSelected : [])
    }

    private var switchButton: some View {
        hostButton("Switch to Native UI", "iphone", id: "web.switchToNative") { nativeShell = true }
    }

    private var settingsButton: some View {
        hostButton("Settings", "gearshape", id: "toolbar.settings") { handle.compose("settings") }
    }

    /// Dictates in the page's box without opening the keyboard: crimson with an amber halo while recording, dimmed while transcribing.
    private var micButton: some View {
        let st = handle.composer.micState
        return Button { handle.compose("dictate") } label: {
            Image(systemName: st == .idle ? "mic" : "mic.fill")
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(st == .recording ? Color.red : Color.primary)
                .symbolEffect(.pulse, isActive: st != .idle)
                .frame(width: 44, height: 44)
                .background(.ultraThinMaterial, in: Circle())
                .overlay { if st == .recording { Circle().stroke(Color.orange, lineWidth: 2) } }
                .shadow(color: st == .recording ? Color.orange.opacity(0.8) : .clear, radius: 8)
                .opacity(st == .working ? 0.6 : 1)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(st == .idle ? "Dictate" : "Stop dictation")
        .accessibilityIdentifier("rail.mic")
    }

    private func hostButton(_ label: String, _ symbol: String, id: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 17, weight: .semibold))
                .frame(width: 44, height: 44)
                .background(.ultraThinMaterial, in: Circle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
        .accessibilityIdentifier(id)
    }

    @ViewBuilder private var content: some View {
        if let base = model.workspaceBase {
            ZStack {
                if let resolved, resolved.base == base, case .success(let p) = resolved.result {
                    let c = cookie(base)
                    PhoneWebHost(base: base, proxy: p, cookie: c, handle: handle)
                        // edge to edge (the page pads with env(safe-area-inset-*)), but ending at the keyboard so the composer stays above it
                        .ignoresSafeArea(.container, edges: .all)
                        // a new proxy, or a sign-in that lands after the view was made (a cold launch), needs a new web view
                        .id("\(base.absoluteString)|\(p?.addr ?? "direct")|\(c?.value.hashValue ?? 0)")
                }
                if let stage {
                    let retry: (() -> Void)? = handle.failure != nil && handle.web != nil ? { _ = handle.web?.load(URLRequest(url: base)) } : nil
                    StartupView(stage: stage, retry: retry, settings: { model.showSettings = true })
                }
            }
        } else {
            ContentUnavailableView {
                Label("No page to load from", systemImage: "rectangle.stack")
            } description: {
                Text("Connect to a node to open the workspace.")
            } actions: {
                Button("Connect to a Node") { model.showSettings = true }
                    .buttonStyle(.borderedProminent)
                    .accessibilityIdentifier("empty.connect")
            }
        }
    }

    /// Dark over the startup backdrop; the web view keeps the system's scheme, which the page follows.
    private var overlayScheme: ColorScheme { stage == nil ? scheme : .dark }

    /// What the startup screen says; nil once the page is up, or with no page to load.
    private var stage: WorkspaceStage? {
        guard let base = model.workspaceBase else { return nil }
        let r = resolved?.base == base ? resolved : nil
        var failure = handle.failure
        if case .failure(let why)? = r?.result { failure = why.reason }
        let s = WebHostPolicy.stage(tailnet: model.tailnet.status.state, usesProxy: TailnetRouting.shouldUseProxy(for: base),
                                    resolved: r != nil, failure: failure, loaded: handle.loaded)
        return s == .ready ? nil : s
    }

    /// A notification tap or `opapp://` link opens its session through the page's own `#s=` route, once the page has loaded.
    private func consumeSelection() {
        guard let ref = model.selection, handle.loaded else { return }
        handle.focus(ref)
        model.selection = nil // so the same ref again reaches the page again
    }

    /// Re-resolves the proxy when the page or the tailnet state changes (a cold launch brings the tailnet up late).
    private var proxyKey: String {
        "\(model.workspaceBase?.absoluteString ?? "")|\(model.tailnet.status.state)|\(model.tailnet.status.isRunning)"
    }

    /// The dev page's sign-in cookie, `op_page=<value>`.
    private func cookie(_ base: URL) -> HTTPCookie? {
        guard case .page(let e) = model.source, let pair = e.cookie, let host = base.host,
              let eq = pair.firstIndex(of: "=") else { return nil }
        var props: [HTTPCookiePropertyKey: Any] = [
            .name: String(pair[..<eq]), .value: String(pair[pair.index(after: eq)...]), .domain: host, .path: "/",
        ]
        if base.scheme?.lowercased() == "https" { props[.secure] = "TRUE" }
        return HTTPCookie(properties: props)
    }
}

/// Before the page is up: ◆ Operator on the Atelier backdrop, the stage, and a way on when it fails.
private struct StartupView: View {
    let stage: WorkspaceStage
    let retry: (() -> Void)?
    let settings: () -> Void

    // the page's dark Atelier tokens: --bg, --fg, --muted, --accent
    private static let bg = Color(red: 0x0f / 255, green: 0x13 / 255, blue: 0x16 / 255)
    private static let fg = Color(red: 0xdd / 255, green: 0xe3 / 255, blue: 0xe8 / 255)
    private static let muted = Color(red: 0x8b / 255, green: 0x97 / 255, blue: 0xa1 / 255)
    private static let accent = Color(red: 0x7f / 255, green: 0xb3 / 255, blue: 0xc7 / 255)

    var body: some View {
        VStack(spacing: 18) {
            HStack(spacing: 10) {
                Text("◆").foregroundStyle(Self.accent)
                Text("Operator").foregroundStyle(Self.fg)
            }
            .font(.title2.weight(.semibold))
            switch stage {
            case .failed, .signIn:
                Text(stage.label).font(.callout).foregroundStyle(Self.muted).multilineTextAlignment(.center)
                HStack(spacing: 12) {
                    if let retry { Button("Retry", action: retry).buttonStyle(.borderedProminent) }
                    Button("Open Settings", action: settings).buttonStyle(.bordered)
                }
            default:
                HStack(spacing: 8) {
                    ProgressView()
                    Text(stage.label)
                }
                .font(.callout)
                .foregroundStyle(Self.muted)
            }
        }
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity) // centred in the safe area, clear of a trailing strip
        .background { Self.bg.ignoresSafeArea() }
        .tint(Self.accent)
        .environment(\.colorScheme, .dark)
    }
}

/// Lets the view reach the web view it hosts, and know when its page has loaded or failed.
@MainActor @Observable
final class PhoneWebHandle {
    @ObservationIgnored weak var web: WKWebView?
    var loaded = false
    /// The last navigation's error, until the next one starts.
    var failure: String?
    /// The page's message box in use, as its last `composer` post said; the rail draws the mic or Send, Attach, and Back from it.
    var composer = ComposerState(visible: false)
    /// Set by the page's `openSettings` post until the view opens the Settings sheet.
    var settingsRequested = false
    /// Set by the page's `openVoice` post until the view opens Voice Mode on that session.
    var voiceRequested: SessionRef?
    @ObservationIgnored private(set) lazy var voice = VoiceController { [weak self] event, detail in self?.dispatch(event, detail) }

    /// Sets the page's `#s=<node>/<session>` route; the ref is an argument, never script text.
    func focus(_ ref: SessionRef) {
        web?.callAsyncJavaScript("location.hash = '#s=' + encodeURIComponent(ref);",
                                 arguments: ["ref": ref.description], in: nil, in: .page, completionHandler: nil)
    }

    /// Sends, attaches or dictates in the page's composer in use, opens its Settings drawer or zooms out: `op-host-compose` with
    /// `"send"`, `"attach"`, `"dictate"`, `"settings"` or `"back"`, as an argument.
    func compose(_ action: String) {
        web?.callAsyncJavaScript("document.dispatchEvent(new CustomEvent('op-host-compose', {detail: action}));",
                                 arguments: ["action": action], in: nil, in: .page, completionHandler: nil)
    }

    /// A document `CustomEvent` to the page; the detail is an argument, never script text.
    private func dispatch(_ event: String, _ detail: [String: Any]) {
        web?.callAsyncJavaScript("document.dispatchEvent(new CustomEvent(name, {detail}));",
                                 arguments: ["name": event, "detail": detail], in: nil, in: .page, completionHandler: nil)
    }

    /// Marks the page's `<html data-rail>` while the rail is up, so the page hides the composer buttons the rail stands in for.
    func rail(_ on: Bool) {
        web?.callAsyncJavaScript("document.documentElement.toggleAttribute('data-rail', on);",
                                 arguments: ["on": on], in: nil, in: .page, completionHandler: nil)
    }
}

/// No form bar (‹ › Done) above the keyboard: the page has one message box, and the bar costs it the height.
private final class BarlessWebView: WKWebView {
    override var inputAccessoryView: UIView? { nil }
}

private struct PhoneWebHost: UIViewRepresentable {
    let base: URL
    let proxy: TailnetMockupProxy?
    let cookie: HTTPCookie?
    let handle: PhoneWebHandle

    private static let script =
        "Object.defineProperty(window,\"opHost\",{value:Object.freeze({platform:\"ios\",version:1,voice:true,pulse:true}),writable:false,configurable:false});"

    func makeCoordinator() -> Coordinator { Coordinator(base: base, handle: handle) }

    func makeUIView(context: Context) -> WKWebView {
        let store = WKWebsiteDataStore.default()
        if let proxy, let (host, port) = proxy.endpoint, let nwPort = NWEndpoint.Port(rawValue: UInt16(port)) {
            var pc = ProxyConfiguration(httpCONNECTProxy: NWEndpoint.hostPort(host: NWEndpoint.Host(host), port: nwPort))
            pc.applyCredential(username: proxy.user, password: proxy.pass)
            store.proxyConfigurations = [pc]
        } else {
            store.proxyConfigurations = []
        }
        let config = WKWebViewConfiguration()
        config.websiteDataStore = store
        config.preferences.javaScriptCanOpenWindowsAutomatically = false
        // A spoken reply plays when its job finishes, after the tap's gesture has ended.
        config.mediaTypesRequiringUserActionForPlayback = []
        config.allowsInlineMediaPlayback = true
        config.userContentController.addUserScript(WKUserScript(source: Self.script, injectionTime: .atDocumentStart, forMainFrameOnly: true))
        config.userContentController.add(context.coordinator, name: "opHost")
        let web = BarlessWebView(frame: .zero, configuration: config)
        web.navigationDelegate = context.coordinator
        web.uiDelegate = context.coordinator
        web.allowsBackForwardNavigationGestures = false
        handle.web = web
        let url = base
        let cookie = cookie
        Task { @MainActor in
            if let cookie { await store.httpCookieStore.setCookie(cookie) }
            web.load(URLRequest(url: url))
        }
        return web
    }

    func updateUIView(_ web: WKWebView, context: Context) {}

    static func dismantleUIView(_ web: WKWebView, coordinator: Coordinator) {
        coordinator.handle.voice.stopAll()
        web.stopLoading()
        web.configuration.userContentController.removeScriptMessageHandler(forName: "opHost")
    }

    @MainActor
    final class Coordinator: NSObject, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler {
        let base: URL
        let handle: PhoneWebHandle

        init(base: URL, handle: PhoneWebHandle) {
            self.base = base
            self.handle = handle
        }

        private func navigate(_ action: WKNavigationAction, newWindow: Bool) -> WKNavigationActionPolicy {
            guard let url = action.request.url else { return .cancel }
            switch WebHostPolicy.decide(url, origin: base, newWindow: newWindow, userClick: action.navigationType == .linkActivated) {
            case .allow: return .allow
            case .cancel: return .cancel
            case .openExternally(let u): openLink(u); return .cancel
            }
        }

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction) async -> WKNavigationActionPolicy {
            navigate(action, newWindow: action.targetFrame == nil)
        }

        func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
            handle.loaded = false
            handle.failure = nil
            handle.composer = ComposerState(visible: false)
            handle.voice.stopAll()
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            if let url = webView.url, WebHostPolicy.sameOrigin(url, base) { handle.loaded = true }
        }

        func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) { failed(error) }

        func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) { failed(error) }

        /// A load cancelled by a newer one is not a failure.
        private func failed(_ error: Error) {
            let e = error as NSError
            if e.domain == NSURLErrorDomain, e.code == NSURLErrorCancelled { return }
            handle.failure = e.localizedDescription
        }

        /// `window.open` (a terminal link) comes here without passing `decidePolicyFor`.
        func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
                     for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
            _ = navigate(action, newWindow: true)
            return nil
        }

        func webView(_ webView: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin, initiatedByFrame frame: WKFrameInfo,
                     type: WKMediaCaptureType, decisionHandler: @escaping (WKPermissionDecision) -> Void) {
            let url = URL(string: "\(origin.protocol)://\(origin.host)" + (origin.port == 0 ? "" : ":\(origin.port)"))
            let grant = url.map { WebHostPolicy.grantsMicrophone(origin: $0, base: base, mainFrame: frame.isMainFrame, microphoneOnly: type == .microphone) } ?? false
            decisionHandler(grant ? .grant : .deny)
        }

        /// Of the page's posts the phone acts only on `composer`, `voice`, `openSettings` and `openVoice`, and only from the chief's main frame.
        func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
            let f = message.frameInfo
            let o = f.securityOrigin
            guard f.isMainFrame, let origin = URL(string: "\(o.protocol)://\(o.host)" + (o.port == 0 ? "" : ":\(o.port)")),
                  WebHostPolicy.sameOrigin(origin, base), let msg = HostMessage.parse(message.body) else { return }
            switch msg {
            case .composer(let c): handle.composer = c
            case .voice(let v): handle.voice.handle(v)
            case .openSettings: handle.settingsRequested = true
            case .openVoice(let ref): handle.voiceRequested = ref
            default: break
            }
        }
    }
}
#endif
