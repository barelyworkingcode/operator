import Foundation

/// A message the page posts to the host (`window.webkit.messageHandlers.opHost`). The set is closed.
public enum HostMessage: Equatable, Sendable {
    case themeChanged(backdrop: RGB, dark: Bool)
    /// A session (`session`) or, from host version 4, a preview (`preview`). drop: where the page released a dragged-out pane, in viewport points; nil for the menu.
    case openWindow(PaneRef, drop: HostPoint? = nil)
    case terminalSlots(occluded: Bool, slots: [TerminalSlot])
    /// iOS, with the rail up: the message box in use, as the rail draws it.
    case composer(ComposerState)
    /// iOS: dictation and read-aloud on the device.
    case voice(VoiceCommand)
    /// iOS: the page's Settings drawer asks for the app's own Settings sheet.
    case openSettings
    /// iOS: the pane menu's Voice chat, Voice Mode on that session.
    case openVoice(SessionRef)

    /// nil for an unknown type, a missing or wrong-typed field, a string over 256 bytes, a number out of range, a bad id, more than 32 slots, an unknown voice command, a ttsSpeak text that is empty or over 65536 bytes, or a backdrop that is not #rrggbb.
    public static func parse(_ body: Any) -> HostMessage? {
        guard let m = body as? [String: Any], let type = bounded(m["type"]) else { return nil }
        switch type {
        case "themeChanged":
            guard let hex = bounded(m["backdrop"]), let rgb = RGB(hex: hex), let dark = m["dark"] as? Bool else { return nil }
            return .themeChanged(backdrop: rgb, dark: dark)
        case "openWindow":
            let ref: PaneRef
            if m["preview"] == nil {
                guard let path = bounded(m["session"]), let s = SessionRef(path: path) else { return nil }
                ref = .session(s)
            } else {
                guard m["session"] == nil, let id = bounded(m["preview"]), let p = PaneRef(preview: id) else { return nil }
                ref = p
            }
            if m["x"] == nil, m["y"] == nil { return .openWindow(ref) }
            guard let x = number(m["x"], -100_000...100_000), let y = number(m["y"], -100_000...100_000) else { return nil }
            return .openWindow(ref, drop: HostPoint(x: x, y: y))
        case "terminalSlots":
            guard let occluded = m["occluded"] as? Bool, let raw = m["slots"] as? [[String: Any]], raw.count <= 32 else { return nil }
            var slots: [TerminalSlot] = []
            for s in raw {
                guard let path = bounded(s["id"]), let ref = SessionRef(path: path),
                      let x = number(s["x"], -100_000...100_000), let y = number(s["y"], -100_000...100_000),
                      let w = number(s["width"], 0...100_000), let h = number(s["height"], 0...100_000) else { return nil }
                slots.append(TerminalSlot(ref: ref, x: x, y: y, width: w, height: h))
            }
            return .terminalSlots(occluded: occluded, slots: slots)
        case "voice":
            guard let command = bounded(m["command"]) else { return nil }
            switch command {
            case "sttStart": return .voice(.sttStart)
            case "sttStop": return .voice(.sttStop)
            case "sttCancel": return .voice(.sttCancel)
            case "ttsStop": return .voice(.ttsStop)
            case "ttsSpeak":
                guard let t = m["text"] as? String, !t.isEmpty, t.utf8.count <= 65536 else { return nil }
                return .voice(.ttsSpeak(t))
            default: return nil
            }
        case "openSettings":
            return .openSettings
        case "openVoice":
            guard let path = bounded(m["session"]), let ref = SessionRef(path: path) else { return nil }
            return .openVoice(ref)
        case "composer":
            guard let visible = m["visible"] as? Bool else { return nil }
            // a page from before the mic moved to the rail posts visible alone
            var c = ComposerState(visible: visible)
            if let v = m["hasText"] { guard let b = v as? Bool else { return nil }; c.hasText = b }
            if let v = m["micAvailable"] { guard let b = v as? Bool else { return nil }; c.micAvailable = b }
            if let v = m["micState"] { guard let s = bounded(v), let st = MicState(rawValue: s) else { return nil }; c.micState = st }
            if let v = m["zoomed"] { guard let b = v as? Bool else { return nil }; c.zoomed = b }
            if let v = m["mode"] { guard let s = bounded(v), let md = RailMode(rawValue: s) else { return nil }; c.mode = md }
            if let v = m["sheet"] { guard let b = v as? Bool else { return nil }; c.sheet = b }
            return .composer(c)
        default:
            return nil
        }
    }

    private static func number(_ v: Any?, _ range: ClosedRange<Double>) -> Double? {
        guard let d = (v as? NSNumber)?.doubleValue, d.isFinite, range.contains(d) else { return nil }
        return d
    }

    private static func bounded(_ v: Any?) -> String? {
        guard let s = v as? String, s.utf8.count <= 256 else { return nil }
        return s
    }
}

/// A voice command the page posts for the device to run.
public enum VoiceCommand: Equatable, Sendable {
    case sttStart, sttStop, sttCancel, ttsSpeak(String), ttsStop
}

/// The page's dictation button: `data-state` on its `.micbtn`.
public enum MicState: String, Sendable {
    case idle, recording, working
}

/// The page's mode, as its top-bar tabs name it.
public enum RailMode: String, Sendable { case pulse, workspace, triage, mesh }

/// What the page says of its message box in use. hasText: text or images; micAvailable: the box offers dictation; zoomed: a pane
/// is zoomed in the workspace, so the rail offers Back; mode: the page's mode; sheet: a page sheet or modal is open.
public struct ComposerState: Equatable, Sendable {
    public var visible: Bool
    public var hasText = false
    public var micAvailable = false
    public var micState = MicState.idle
    public var zoomed = false
    public var mode = RailMode.workspace
    public var sheet = false

    public init(visible: Bool, hasText: Bool = false, micAvailable: Bool = false, micState: MicState = .idle, zoomed: Bool = false, mode: RailMode = .workspace, sheet: Bool = false) {
        self.visible = visible; self.hasText = hasText; self.micAvailable = micAvailable; self.micState = micState; self.zoomed = zoomed; self.mode = mode; self.sheet = sheet
    }
}

/// The rail's primary button, above Attach: dictate, send, or neither.
public enum RailPrimary: Equatable, Sendable {
    case none, mic, send
}

public struct RailButtons: Equatable, Sendable {
    public let settings, attach, back: Bool
    public let primary: RailPrimary

    public init(settings: Bool, attach: Bool, primary: RailPrimary, back: Bool = false) {
        self.settings = settings; self.attach = attach; self.primary = primary; self.back = back
    }
}

/// A point the page reports, in viewport points.
public struct HostPoint: Equatable, Sendable {
    public let x, y: Double
    public init(x: Double, y: Double) { self.x = x; self.y = y }
}

/// Where a native terminal sits over the page: the slot's rect in points, from the web view's top-left.
public struct TerminalSlot: Equatable, Sendable {
    public let ref: SessionRef
    public let x, y, width, height: Double
}

public struct RGB: Equatable, Sendable {
    public let red, green, blue: Double // 0...1

    /// `#rrggbb`.
    public init?(hex: String) {
        let digits = hex.dropFirst()
        guard hex.hasPrefix("#"), digits.count == 6, digits.allSatisfy(\.isHexDigit), let v = UInt32(digits, radix: 16) else { return nil }
        red = Double((v >> 16) & 255) / 255
        green = Double((v >> 8) & 255) / 255
        blue = Double(v & 255) / 255
    }
}

/// What the iOS web workspace shows until its page is up.
public enum WorkspaceStage: Equatable, Sendable {
    case connectingTailnet, signIn, startingProxy, loading, ready
    case failed(String)

    /// The stage line; the reason for a failure, empty once ready.
    public var label: String {
        switch self {
        case .connectingTailnet: return "Connecting to tailnet…"
        case .signIn: return "Sign in to Tailscale"
        case .startingProxy: return "Starting local proxy…"
        case .loading: return "Loading workspace…"
        case .ready: return ""
        case .failed(let why): return why
        }
    }
}

public enum WebNavigation: Equatable, Sendable {
    case allow, cancel, openExternally(URL)
}

/// Where the web workspace may go: the chief's own origin stays in the view, other http(s) links open in the browser.
public enum WebHostPolicy {
    /// origin: the page base. newWindow: targetFrame == nil, or a createWebViewWith request. userClick: navigationType == .linkActivated.
    public static func decide(_ url: URL, origin: URL, newWindow: Bool, userClick: Bool) -> WebNavigation {
        let scheme = url.scheme?.lowercased() ?? ""
        if !newWindow, url.absoluteString == "about:blank" || url.absoluteString == "about:srcdoc" { return .allow }
        if !newWindow, sameOrigin(url, origin) { return .allow }
        if scheme == "http" || scheme == "https", newWindow || userClick { return .openExternally(url) }
        return .cancel
    }

    /// Scheme, lowercased host and effective port.
    public static func sameOrigin(_ a: URL, _ b: URL) -> Bool {
        guard let sa = a.scheme?.lowercased(), let ha = a.host?.lowercased(), !ha.isEmpty,
              let sb = b.scheme?.lowercased(), let hb = b.host?.lowercased() else { return false }
        return sa == sb && ha == hb && port(a, sa) == port(b, sb)
    }

    /// The page's voice button: the microphone alone, for the chief's main frame. Never the camera.
    public static func grantsMicrophone(origin: URL, base: URL, mainFrame: Bool, microphoneOnly: Bool) -> Bool {
        mainFrame && microphoneOnly && sameOrigin(origin, base)
    }

    /// usesProxy: TailnetRouting.shouldUseProxy(for: base). resolved: the proxy was resolved for the current base.
    /// failure: the proxy's or the navigation's error. loaded: the page finished on the chief's origin.
    public static func stage(tailnet: TailnetState, usesProxy: Bool, resolved: Bool, failure: String?, loaded: Bool) -> WorkspaceStage {
        if usesProxy, tailnet == .needsLogin || tailnet == .needsAuth { return .signIn }
        if usesProxy, tailnet == .starting { return .connectingTailnet }
        if !resolved { return .startingProxy }
        if let failure { return .failed(failure) }
        return loaded ? .ready : .loading
    }

    private static func port(_ u: URL, _ scheme: String) -> Int { u.port ?? (scheme == "https" ? 443 : 80) }

    /// The iOS web workspace's trailing rail, phones only: compact height, wider than tall (a foldable keeps a regular height in
    /// landscape), or a trailing safe-area strip wide enough for its buttons (a foldable has one in portrait too).
    public static func showsRail(compactHeight: Bool, phone: Bool, width: Double, height: Double, trailingInset: Double) -> Bool {
        phone && (compactHeight || width > height || trailingInset >= 44)
    }

    /// Without a message box, Settings alone. Otherwise the mic while it records or transcribes, or while the box is empty and
    /// offers dictation, else Send, above Attach. With the keyboard up the rail drops the mic unless it is busy, to stay short under
    /// the status bar. Back sits on top while a pane is zoomed, and goes while the keyboard is up, so Send stays below the status bar.
    public static func railButtons(_ c: ComposerState, keyboard: Bool) -> RailButtons {
        let back = c.zoomed && !keyboard
        guard c.visible else { return RailButtons(settings: true, attach: false, primary: .none, back: back) }
        let busy = c.micState != .idle
        let mic = busy || (!keyboard && !c.hasText && c.micAvailable)
        return RailButtons(settings: false, attach: true, primary: mic ? .mic : .send, back: back)
    }
}
