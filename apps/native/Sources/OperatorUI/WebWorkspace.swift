#if canImport(SwiftUI) && canImport(WebKit) && canImport(SwiftTerm) && os(macOS)
import SwiftUI
import WebKit
import Network
import AppKit
import OperatorCore

/// The main window's web workspace: the chief's own page in one `WKWebView`, signed in already. On the tailnet every
/// request leaves through the bridge's chief-only CONNECT proxy; a dev page gets the app's `op_page` cookie.
/// Navigation stays on the chief's origin, and the page may post only the closed set of `HostMessage`s, from its main frame.
struct WebWorkspace: View {
    /// A session or preview shown alone in its own window; nil is the main workspace.
    var solo: PaneRef? = nil
    @Environment(AppModel.self) private var model
    @Environment(\.openWindow) private var openWindow
    @State private var handle = WebHandle()
    @State private var resolved: ResolvedProxy?

    private struct ResolvedProxy {
        let base: URL
        let result: Result<TailnetMockupProxy?, MockupProxyUnavailable>
    }

    var body: some View {
        Group {
            if let base = model.workspaceBase {
                if let resolved, resolved.base == base {
                    switch resolved.result {
                    case .success(let p):
                        WebHostView(base: base, proxy: p, cookie: cookie(base), handle: handle, solo: solo, zoom: model.display.pageZoom,
                                    onWindow: { w in DispatchQueue.main.async { place(w) } }) { ref, drop in
                            if let drop { model.drops[ref] = drop }
                            openWindow(id: AppWindow.session, value: ref)
                        }
                            .overlay(alignment: .topLeading) { TerminalOverlay(occluded: handle.occluded, slots: handle.slots, topInset: handle.topInset, surface: SwiftTermSurface(handle: handle)) }
                            .id("\(base.absoluteString)|\(p?.addr ?? "direct")") // a new proxy needs a new web view
                    case .failure(let why):
                        ContentUnavailableView("Cannot load the workspace", systemImage: "network.slash", description: Text(why.reason))
                    }
                } else {
                    ProgressView()
                }
            } else {
                ContentUnavailableView("No page to load from", systemImage: "rectangle.stack",
                                       description: Text("Connect to a node to open the workspace."))
            }
        }
        .ignoresSafeArea(edges: solo == nil ? .all : [])
        .toolbar {
            if let solo {
                ToolbarItem(placement: .primaryAction) {
                    Button { dockBack(solo) } label: { Label("Dock Back", systemImage: "arrow.down.right.and.arrow.up.left") }
                        .help("Return this pane to the workspace window")
                }
            }
        }
        .task(id: proxyKey) {
            guard let base = model.workspaceBase else { resolved = nil; return }
            if TailnetRouting.shouldUseProxy(for: base), model.tailnet.status.state == .starting { resolved = nil; return }
            resolved = ResolvedProxy(base: base, result: model.mockupProxy(for: base))
        }
        .onChange(of: model.selection) { consumeSelection() }
        .onChange(of: pendingDrop) { if let w = handle.web?.window { place(w) } }
        .onChange(of: handle.loaded) { consumeSelection() }
        .focusedSceneValue(\.webReload, { handle.web?.reload() })
        .onChange(of: model.display.pageZoom) { _, z in handle.web?.pageZoom = CGFloat(z) }
        .background { // ⌘= as well as the menu's ⌘+, as browsers take it
            Button("Zoom In") { model.display.zoomIn() }
                .keyboardShortcut("=")
                .hidden()
        }
        .onAppear { if solo == nil { model.mainWeb = handle } }
        .onDisappear {
            if solo == nil {
                model.webFocused = nil
                if model.mainWeb === handle { model.mainWeb = nil }
            } else {
                if model.dock?.popup === handle { model.dock = nil }
                if case .preview(let id)? = solo { model.mainWeb?.restorePreview(id) }
            }
        }
    }

    /// The main workspace sends the selected session to its page once that page has loaded; until then the selection waits.
    /// A pending Dock Back also asks for the pane-open completion.
    private func consumeSelection() {
        guard solo == nil, handle.loaded, let ref = model.selection else { return }
        let dock = model.dock?.ref == ref ? model.dock : nil
        handle.focus(ref, onOpened: dock.map { d in { ok in finishDock(d, opened: ok) } })
        model.webFocused = ref
        model.selection = nil // so the same ref again reaches the page again
    }

    private var pendingDrop: DropPoint? { solo.flatMap { model.drops[$0] } }

    /// Puts a solo window where its pane was dropped: on that display, or the source display in a gap between displays, inside the visible area.
    private func place(_ w: NSWindow) {
        guard let solo, let d = model.drops.removeValue(forKey: solo) else { return }
        guard let vis = (NSScreen.screens.first { $0.frame.contains(d.point) } ?? d.source ?? w.screen ?? NSScreen.main)?.visibleFrame else { return }
        var f = w.frame
        f.size = NSSize(width: min(f.width, vis.width), height: min(f.height, vis.height))
        f.origin = NSPoint(x: d.point.x - f.width / 2, y: d.point.y - f.height + 24)
        f.origin.x = min(max(f.origin.x, vis.minX), vis.maxX - f.width)
        f.origin.y = min(max(f.origin.y, vis.minY), vis.maxY - f.height)
        w.setFrame(f, display: true)
    }

    private func finishDock(_ d: PendingDock, opened: Bool) {
        guard model.dock?.ref == d.ref, model.dock?.popup === d.popup else { return }
        model.dock = nil
        if opened { d.popup?.web?.window?.close() }
    }

    /// The popup returns its session through the main workspace's own selection route, opening that window if it is closed.
    /// A preview window just closes: its onDisappear returns the preview to the main page.
    private func dockBack(_ ref: PaneRef) {
        if case .session(let s) = ref {
            model.dock = PendingDock(ref: s, popup: handle)
            model.selection = s
        }
        if let w = model.mainWeb?.web?.window { w.makeKeyAndOrderFront(nil) } else { openWindow(id: AppWindow.main) }
        if case .preview = ref { handle.web?.window?.close() }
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

/// How the overlay draws one terminal. A GhosttyKit surface replaces `SwiftTermSurface` here and nowhere else.
@MainActor protocol NativeTerminalSurface {
    associatedtype Surface: View
    /// One live session's terminal: attaches when it appears, fills the frame it is given. When it disappears it detaches
    /// only if the page dropped that pane; otherwise it ends its stream and the tool keeps running.
    func surface(_ ref: SessionRef, row: SessionRow) -> Surface
}

struct SwiftTermSurface: NativeTerminalSurface {
    let handle: WebHandle

    func surface(_ ref: SessionRef, row: SessionRow) -> some View {
        TerminalPane(ref: ref, row: row, takesKeys: false, leaves: { [handle] in handle.droppedPanes.contains(ref) })
    }
}

/// Native terminals over the page's slots. While occluded they stay mounted, hidden, and clicks reach the page.
struct TerminalOverlay<S: NativeTerminalSurface>: View {
    @Environment(AppModel.self) private var model
    let occluded: Bool
    let slots: [TerminalSlot]
    let topInset: CGFloat
    let surface: S

    var body: some View {
        ZStack(alignment: .topLeading) {
            ForEach(slots, id: \.ref) { slot in
                let visible = slot.width > 0 && slot.height > 0 // an off-screen pane stays mounted, so its stream lives
                let z = model.display.pageZoom // the page reports CSS pixels; the zoom makes them points
                Group {
                    if let row = model.store.row(slot.ref) {
                        surface.surface(slot.ref, row: row)
                    } else {
                        notLoaded
                    }
                }
                .frame(width: slot.width * z, height: slot.height * z)
                .clipped()
                .opacity(visible ? 1 : 0)
                .allowsHitTesting(visible)
                .offset(x: slot.x * z, y: slot.y * z + topInset)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .opacity(occluded ? 0 : 1)
        .allowsHitTesting(!occluded)
    }

    /// The app has not read this session yet: the connection state instead of an empty slot.
    private var notLoaded: some View {
        let store = model.store
        let state: String
        switch store.connection {
        case .idle: state = "offline"
        case .connecting: state = "connecting"
        case .live: state = "loading the session"
        case .lost(let why): state = store.credentialRefused ? "refused: the chief refused this device" : "lost: \(why)"
        }
        return VStack(spacing: 8) {
            Text(state).font(.caption.monospaced()).foregroundStyle(.secondary)
            if store.connection != .live { Button("Retry") { store.start() }.buttonStyle(.borderless).font(.caption) }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(SwiftUI.Color(white: 0.07))
    }
}

/// Where a dragged-out pane was released, in screen points, and the display it left.
struct DropPoint: Equatable {
    let point: NSPoint
    let source: NSScreen?
}

/// A Dock Back waiting for the main page to open the session's pane.
struct PendingDock {
    let ref: SessionRef
    weak var popup: WebHandle?
}

/// Lets the view reach the web view it hosts, for native → web calls.
@MainActor @Observable
final class WebHandle {
    /// A new web view is a new page: its first report says nothing about which panes the owner dropped.
    @ObservationIgnored weak var web: WKWebView? { didSet { reported = false; droppedPanes = [] } }
    private(set) var loaded = false
    private(set) var occluded = false
    private(set) var slots: [TerminalSlot] = []
    /// How far below the web view's top the page's viewport starts: the slots are in the page's coordinates.
    private(set) var topInset: CGFloat = 0
    /// Sessions whose slot this page removed between two of its reports: the page dropped the pane (Chat, closing it).
    @ObservationIgnored private(set) var droppedPanes: Set<SessionRef> = []
    @ObservationIgnored private var reported = false

    /// The page's latest terminal slots. When an overlay opens or a slot goes, the keys go back to the page.
    func update(occluded: Bool, slots: [TerminalSlot]) {
        let now = Set(slots.map(\.ref))
        if reported { droppedPanes.formUnion(Set(self.slots.map(\.ref)).subtracting(now)) }
        droppedPanes.subtract(now)
        reported = true
        let shown = Set(self.slots.filter { $0.width > 0 && $0.height > 0 }.map(\.ref))
        let dropped = !shown.subtracting(slots.filter { $0.width > 0 && $0.height > 0 }.map(\.ref)).isEmpty
        if occluded != self.occluded { self.occluded = occluded }
        if slots != self.slots { self.slots = slots; measureInset() }
        guard occluded || dropped, let web, let w = web.window else { return }
        let r = w.firstResponder
        if r !== web, !((r as? NSView)?.isDescendant(of: web) ?? false) { w.makeFirstResponder(web) }
    }

    private func measureInset() {
        web?.callAsyncJavaScript("return innerHeight", arguments: [:], in: nil, in: .page) { [weak self] result in
            guard let self, let web = self.web, case .success(let v) = result, let h = v as? Double else { return }
            let inset = max(0, web.bounds.height - CGFloat(h) * web.pageZoom)
            if inset != self.topInset { self.topInset = inset }
        }
    }

    /// The chief page finished loading, so a hash set now reaches its `hashchange` handler.
    func markLoaded() { loaded = true }

    /// The page's own `#s=<node>/<session>` route opens the pane; the ref is an argument, never script text.
    /// With onOpened, it reports whether the page then opened that pane; a later focus ends the wait with false.
    func focus(_ ref: SessionRef, onOpened: ((Bool) -> Void)? = nil) {
        let script = """
        window.__opDock?.(false);
        if (!wait) { location.hash = '#s=' + encodeURIComponent(ref); return false; }
        return await new Promise(done => {
          const on = e => { if (e.detail === ref) fin(true); };
          const fin = ok => { document.removeEventListener('op-pane-opened', on); if (window.__opDock === fin) window.__opDock = null; done(ok); };
          window.__opDock = fin;
          document.addEventListener('op-pane-opened', on);
          location.hash = '#s=' + encodeURIComponent(ref);
        });
        """
        web?.callAsyncJavaScript(script, arguments: ["ref": ref.description, "wait": onOpened != nil], in: nil, in: .page) { result in
            guard let onOpened else { return }
            if case .success(let v) = result, v as? Bool == true { onOpened(true) } else { onOpened(false) }
        }
    }

    /// The page's `#p=<preview id>` route returns a torn-off preview to the workspace; the id is an argument, never script text.
    func restorePreview(_ id: String) {
        web?.callAsyncJavaScript("location.hash = '#p=' + encodeURIComponent(id);", arguments: ["id": id], in: nil, in: .page) { _ in }
    }
}

private struct WebHostView: NSViewRepresentable {
    let base: URL
    let proxy: TailnetMockupProxy?
    let cookie: HTTPCookie?
    let handle: WebHandle
    let solo: PaneRef?
    let zoom: Double
    let onWindow: (NSWindow) -> Void
    let openWindow: (PaneRef, DropPoint?) -> Void

    /// The frozen host bootstrap; a solo ref goes in as a JSON string.
    private var script: String {
        let ref = solo.flatMap { try? JSONEncoder().encode($0.description) }.flatMap { String(data: $0, encoding: .utf8) }
        let extra = ref.map { ",solo:\($0)" } ?? ""
        return "Object.defineProperty(window,\"opHost\",{value:Object.freeze({platform:\"macos\",version:4\(extra)}),writable:false,configurable:false});"
    }

    func makeCoordinator() -> Coordinator { Coordinator(base: base, handle: handle, solo: solo != nil, openWindow: openWindow) }

    func makeNSView(context: Context) -> HostContainer {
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
        config.userContentController.addUserScript(WKUserScript(source: script, injectionTime: .atDocumentStart, forMainFrameOnly: true))
        config.userContentController.add(context.coordinator, name: "opHost")
        let web = WKWebView(frame: .zero, configuration: config)
        web.navigationDelegate = context.coordinator
        web.uiDelegate = context.coordinator
        web.allowsBackForwardNavigationGestures = false
        web.pageZoom = CGFloat(zoom)
        context.coordinator.web = web
        handle.web = web
        let url = base
        Task { @MainActor in
            if let cookie { await store.httpCookieStore.setCookie(cookie) }
            web.load(URLRequest(url: url))
        }
        let container = HostContainer(web: web, solo: solo != nil)
        container.onWindow = onWindow
        return container
    }

    func updateNSView(_ view: HostContainer, context: Context) {}

    static func dismantleNSView(_ view: HostContainer, coordinator: Coordinator) {
        view.restoreChrome()
        view.web.stopLoading()
        view.web.configuration.userContentController.removeScriptMessageHandler(forName: "opHost")
    }

    @MainActor
    final class Coordinator: NSObject, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler {
        let base: URL
        let handle: WebHandle
        let solo: Bool
        let openWindow: (PaneRef, DropPoint?) -> Void
        weak var web: WKWebView?

        init(base: URL, handle: WebHandle, solo: Bool, openWindow: @escaping (PaneRef, DropPoint?) -> Void) {
            self.base = base
            self.handle = handle
            self.solo = solo
            self.openWindow = openWindow
        }

        private func navigate(_ action: WKNavigationAction, newWindow: Bool) -> WKNavigationActionPolicy {
            guard let url = action.request.url else { return .cancel }
            switch WebHostPolicy.decide(url, origin: base, newWindow: newWindow, userClick: action.navigationType == .linkActivated) {
            case .allow: return .allow
            case .cancel: return .cancel
            case .openExternally(let u): NSWorkspace.shared.open(u); return .cancel
            }
        }

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction) async -> WKNavigationActionPolicy {
            navigate(action, newWindow: action.targetFrame == nil)
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            if let url = webView.url, WebHostPolicy.sameOrigin(url, base) { handle.markLoaded() }
        }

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

        /// A viewport point (CSS pixels) as a screen point; the web view maps its flipped coordinates.
        private func screenPoint(_ p: HostPoint) -> DropPoint? {
            guard let web, let w = web.window else { return nil }
            return DropPoint(point: w.convertPoint(toScreen: web.convert(NSPoint(x: CGFloat(p.x) * web.pageZoom, y: CGFloat(p.y) * web.pageZoom), to: nil)), source: w.screen)
        }

        func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
            let f = message.frameInfo
            let o = f.securityOrigin
            guard f.isMainFrame, let origin = URL(string: "\(o.protocol)://\(o.host)" + (o.port == 0 ? "" : ":\(o.port)")),
                  WebHostPolicy.sameOrigin(origin, base), let msg = HostMessage.parse(message.body) else { return }
            switch msg {
            case .openWindow(let ref, let drop):
                if !solo { openWindow(ref, drop.flatMap(screenPoint)) }
            case .terminalSlots(let occluded, let slots):
                handle.update(occluded: occluded, slots: slots)
            case .themeChanged(let c, let dark):
                let color = NSColor(srgbRed: c.red, green: c.green, blue: c.blue, alpha: 1)
                web?.underPageBackgroundColor = color
                web?.window?.backgroundColor = color
                web?.window?.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
            case .composer, .voice, .openSettings, .openVoice:
                break
            }
        }
    }
}

/// The web view with a native drag area over the page's left top-bar gap, and the window's title bar hidden while it is in one.
private final class HostContainer: NSView {
    static let gap = NSSize(width: 140, height: 48)
    let web: WKWebView
    private weak var chromeWindow: NSWindow?
    private var saved: (visibility: NSWindow.TitleVisibility, transparent: Bool, mask: NSWindow.StyleMask, toolbar: Bool?,
                        appearance: NSAppearance?, background: NSColor)?

    /// The host whose chrome a window carries now.
    private static let hosts = NSMapTable<NSWindow, HostContainer>.weakToWeakObjects()
    private let solo: Bool
    var onWindow: ((NSWindow) -> Void)?

    init(web: WKWebView, solo: Bool) {
        self.web = web
        self.solo = solo
        super.init(frame: .zero)
        web.frame = bounds
        web.autoresizingMask = [.width, .height]
        addSubview(web)
        guard !solo else { return } // a solo window keeps its standard title bar
        let drag = DragArea(frame: NSRect(x: 0, y: bounds.height - Self.gap.height, width: Self.gap.width, height: Self.gap.height))
        drag.autoresizingMask = [.maxXMargin, .minYMargin]
        addSubview(drag)
    }

    required init?(coder: NSCoder) { fatalError("not used") }

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        if solo, let w = window { onWindow?(w) }
        guard !solo, let w = window, saved == nil else { return }
        chromeWindow = w
        Self.hosts.setObject(self, forKey: w)
        saved = (w.titleVisibility, w.titlebarAppearsTransparent, w.styleMask, w.toolbar?.isVisible, w.appearance, w.backgroundColor)
        w.titleVisibility = .hidden
        w.titlebarAppearsTransparent = true
        w.styleMask.insert(.fullSizeContentView)
        w.toolbar?.isVisible = false
    }

    /// Called from dismantleNSView, inside a SwiftUI update: the window is changed after it, never during it.
    func restoreChrome() {
        guard let w = chromeWindow, let s = saved else { return }
        saved = nil
        DispatchQueue.main.async { [weak w] in
            guard let w, w.isVisible, !w.styleMask.contains(.fullScreen) else { return }
            if let cur = Self.hosts.object(forKey: w), cur !== self { return } // a host mounted since owns the chrome now
            Self.hosts.removeObject(forKey: w)
            w.titleVisibility = s.visibility
            w.titlebarAppearsTransparent = s.transparent
            if w.styleMask != s.mask { w.styleMask = s.mask }
            if let t = s.toolbar { w.toolbar?.isVisible = t }
            w.appearance = s.appearance
            w.backgroundColor = s.background
        }
    }
}

private final class DragArea: NSView {
    override var mouseDownCanMoveWindow: Bool { false }

    override func mouseDown(with event: NSEvent) {
        if event.clickCount == 2 { window?.performZoom(nil) } else { window?.performDrag(with: event) }
    }
}
#endif
