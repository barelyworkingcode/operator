#if canImport(SwiftUI) && canImport(SwiftTerm)
import SwiftUI
import SwiftTerm
import CoreText
import OperatorCore

/// A terminal session, drawn by SwiftTerm from the node's `terminal` stream.
///
/// The node owns the grid (the smallest viewer wins), so the pane tells the node what fits its slot
/// (`resize`) and draws the grid the node answers (`size`), centred, exactly as the page does. On
/// `attached` the pane sends `take`, so keys flow once the node turns input on. Like the page, it never
/// sets a title from the output, has no OSC 52 clipboard, ignores OSC 8 links and opens only plain
/// http(s) URLs.
private struct Attach: Hashable {
    let ref: SessionRef
    let live: Bool
}

struct TerminalPane: View {
    @Environment(AppModel.self) private var model
    let ref: SessionRef
    let row: SessionRow
    /// false: an attaching terminal does not take the keys from whatever has them.
    var takesKeys = true
    /// Read as the pane goes: true when the owner left the Terminal view, so the session leaves its terminal. Otherwise
    /// (a window closed, a remount) the stream is dropped and the tool keeps running.
    let leaves: @MainActor () -> Bool
    @State private var term = TerminalController()
    /// The page zoom scales the terminal with the page around it.
    private var fontSize: Double { model.display.terminalFontSize * model.display.pageZoom }

    var body: some View {
        VStack(spacing: 0) {
            GeometryReader { geo in
                let f = term.frame(in: geo.size)
                // The view keeps the node's grid while the slot is dragged smaller, cut off at the edge instead of
                // reflowing each frame; the node's answer to the settled size redraws it once.
                let fits = f.width <= geo.size.width && f.height <= geo.size.height
                ZStack {
                    SwiftUI.Color(white: 0.07) // SwiftTerm has its own Color
                    TerminalHost(controller: term, fontSize: CGFloat(fontSize))
                        .frame(width: f.width, height: f.height)
                }
                .frame(width: geo.size.width, height: geo.size.height, alignment: fits ? .center : .topLeading)
                .clipped()
                .onAppear { term.slot(geo.size) }
                .onChange(of: geo.size) { _, s in term.slot(s) }
            }
            HStack(spacing: 6) {
                Circle().fill(term.statusColor).frame(width: 7, height: 7)
                Text(term.status).font(.caption2.monospaced()).foregroundStyle(.secondary)
                Spacer()
                if let g = term.grid { Text("\(g.cols)×\(g.rows)").font(.caption2.monospaced()).foregroundStyle(.secondary) }
                if term.canToggleInput {
                    Button { term.toggleInput() } label: {
                        Text(term.phase == .live ? "Release" : "Take")
                        #if os(iOS)
                            .touchTarget()
                        #endif
                    }
                        .buttonStyle(.borderless)
                        .font(.caption)
                        .help(term.phase == .live ? "Hand the keys back and only watch" : "Type into this terminal")
                }
                #if os(iOS)
                if term.phase == .live {
                    Button { term.focus() } label: { Label("Keyboard", systemImage: "keyboard").labelStyle(.iconOnly).touchTarget() }
                        .buttonStyle(.borderless)
                }
                #endif
            }
            #if os(iOS)
            .padding(.horizontal, 10)
            .tint(.primary)
            #else
            .padding(.horizontal, 10).padding(.vertical, 4)
            #endif
            .background(.bar)
        }
        // Again when the socket comes back (a dropped network, a node restart): the old stream died with it.
        .task(id: Attach(ref: ref, live: model.store.connection == .live)) {
            let lock = model.lock
            term.onInput = { lock.activity() }
            await term.run(store: model.store, ref: ref, row: row, takesKeys: takesKeys)
        }
        .onAppear {
            term.setFontSize(CGFloat(fontSize))
            #if os(macOS)
            term.watchControlKeys()
            #endif
        }
        .onChange(of: fontSize) { _, s in term.setFontSize(CGFloat(s)) } // Settings terminal text, View > Zoom
        .focusedSceneValue(\.terminalInputToggle, term.canToggleInput ? { term.toggleInput() } : nil) // Session > Take/Release Keys
        .onDisappear { term.detach(leaving: leaves()) }
    }
}

@MainActor
@Observable
final class TerminalController {
    struct Grid: Equatable { var cols: Int; var rows: Int }

    enum Phase: Equatable {
        case connecting, waiting, viewing, live, ended(String), failed(String)
    }

    private(set) var phase = Phase.connecting
    private(set) var grid: Grid?
    @ObservationIgnored weak var view: TerminalView?
    @ObservationIgnored private var channel: TerminalChannel?
    @ObservationIgnored private var lastFit: Grid?
    @ObservationIgnored private var slotSize: CGSize = .zero
    @ObservationIgnored private var fitTask: Task<Void, Never>?
    private var widthFix: CGFloat = 0
    /// The font size the view draws at; read by `frame(in:)` so a change redraws the frame.
    private(set) var fontSize = CGFloat(TerminalFontSize.standard)
    @ObservationIgnored private var early: [Data] = [] // output that came before the view existed
    @ObservationIgnored private var wantsInput = true
    /// Keys count as the owner's activity for the app lock.
    @ObservationIgnored var onInput: @MainActor () -> Void = {}

    static let minCols = 20, minRows = 5
    /// The pause in a resize drag that sends the new size to the node.
    static let settle: UInt64 = 100_000_000

    var status: String {
        switch phase {
        case .connecting: return "connecting"
        case .waiting: return "Waiting for idle"
        case .viewing: return "View only"
        case .live: return "Live"
        case .ended(let s): return s
        case .failed(let s): return s
        }
    }

    var statusColor: SwiftUI.Color {
        switch phase {
        case .live: return .green
        case .viewing, .connecting, .waiting: return .orange
        case .ended: return .secondary
        case .failed: return .red
        }
    }

    // MARK: stream

    func run(store: MeshStore, ref: SessionRef, row: SessionRow, takesKeys: Bool = true) async {
        close() // a stream from before a reconnect
        guard row.state.isLive else {
            phase = .ended(row.reason.map { "Exited (\($0))" } ?? "Exited")
            return
        }
        guard store.connection == .live else {
            phase = .failed("offline: reattaches when the connection is back")
            return
        }
        while true {
            var reachedAttached = false
            phase = .connecting
            guard let ch = await store.terminal(ref), !Task.isCancelled else {
                if !Task.isCancelled { phase = .failed("not connected") }
                return
            }
            channel = ch
            grid = nil
            early = []
            view?.feed(text: "\u{1b}c") // RIS: the node replays the screen on attach
            do {
                for try await ev in ch.events {
                    switch ev {
                    case .output(let d):
                        if let v = view { v.feed(byteArray: ArraySlice(d)) } else { early.append(d) }
                    case .waiting:
                        phase = .waiting
                    case .attached(let c, let r):
                        reachedAttached = true
                        grid = Grid(cols: c, rows: r)
                        phase = .viewing
                        lastFit = nil
                        sendFit()
                        if wantsInput { await ch.take() }
                    case .size(let c, let r):
                        grid = Grid(cols: c, rows: r)
                    case .input(let on):
                        phase = on ? .live : .viewing
                        #if os(macOS)
                        if on, takesKeys { focus() }
                        #endif
                    }
                }
                guard !Task.isCancelled else { return } // a newer run owns the state
                phase = .ended(ch.exit?.label ?? "Detached")
            } catch {
                guard !Task.isCancelled else { return }
                if reachedAttached, store.connection == .live, (error as? WireError)?.code == "failed" {
                    channel = nil
                    continue // the node dropped the stream, not the socket: reattach for the replay
                }
                phase = .failed((error as? LocalizedError)?.errorDescription ?? "the terminal stream failed")
            }
            channel = nil
            return
        }
    }

    var canToggleInput: Bool { phase == .live || phase == .viewing }

    /// The owner's toggle, as on the page: take the keys, or hand them back and only watch.
    func toggleInput() {
        guard let ch = channel, canToggleInput else { return }
        wantsInput = phase != .live
        Task {
            if wantsInput { await ch.take() } else { await ch.control(.release) }
        }
    }

    /// Keys go to the terminal view: the Mac keyboard, or the iOS on-screen one.
    func focus() {
        guard let v = view else { return }
        #if os(macOS)
        v.window?.makeFirstResponder(v)
        #else
        _ = v.becomeFirstResponder()
        #endif
    }

    /// leaving detaches, as Chat does; otherwise the stream just ends and the node keeps the session in its terminal.
    func close(leaving: Bool = true) {
        fitTask?.cancel()
        let ch = channel
        channel = nil
        Task { if leaving { await ch?.close() } else { await ch?.drop() } }
    }

    #if os(macOS)
    @ObservationIgnored private var keyMonitor: Any?

    /// Control keys (⌃L, ⌃C, ⌃R, ⌃U…) go to the program while the terminal is live and has the keys, before a
    /// menu or a SwiftUI shortcut (⌃. ⌃, ⌃/) can take them; ⌘ keys stay the app's. SwiftTerm's own key
    /// handling cannot be overridden from here, so a local monitor hands the key to the view first.
    func watchControlKeys() {
        guard keyMonitor == nil else { return }
        keyMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
            MainActor.assumeIsolated {
                let mods = event.modifierFlags.intersection(.deviceIndependentFlagsMask)
                guard mods.contains(.control), !mods.contains(.command),
                      let self, self.phase == .live, let v = self.view,
                      let w = v.window, w.isKeyWindow, w.firstResponder === v else { return event }
                v.keyDown(with: event)
                return nil
            }
        }
    }
    #endif

    /// The pane is gone: the stream ends and the keys go back to the app.
    func detach(leaving: Bool) {
        close(leaving: leaving)
        #if os(macOS)
        if let m = keyMonitor { NSEvent.removeMonitor(m) }
        keyMonitor = nil
        #endif
    }

    func attach(_ v: TerminalView) {
        view = v
        #if os(macOS)
        watchControlKeys()
        v.bellStyle = .none // the default beeps for every BEL, including ones replayed on attach
        #endif
        for d in early { v.feed(byteArray: ArraySlice(d)) }
        early = []
    }

    /// A new font size: the view redraws at once, and the node hears the grid that now fits the slot.
    func setFontSize(_ size: CGFloat) {
        fontSize = size
        guard let v = view, v.font.pointSize != size else { return }
        v.font = Self.font(size)
        widthFix = 0
        lastFit = nil
        sendFit()
    }

    #if os(macOS)
    static func font(_ size: CGFloat) -> NSFont { NSFont.monospacedSystemFont(ofSize: size, weight: .regular) }
    #else
    static func font(_ size: CGFloat) -> UIFont { UIFont.monospacedSystemFont(ofSize: size, weight: .regular) }
    #endif

    func keys(_ bytes: ArraySlice<UInt8>) {
        onInput()
        guard phase == .live, let ch = channel else { return } // input off: dropped, as on the page
        let d = Data(bytes)
        Task { await ch.send(d) }
    }

    // MARK: size

    /// The slot changed: tell the node what fits. The first size goes at once; a window or divider drag sends
    /// one resize when it pauses for `settle`, not one per frame.
    func slot(_ size: CGSize) {
        let first = slotSize == .zero
        slotSize = size
        fitTask?.cancel()
        if first {
            sendFit()
            return
        }
        fitTask = Task {
            try? await Task.sleep(nanoseconds: Self.settle)
            guard !Task.isCancelled else { return }
            sendFit()
        }
    }

    private func sendFit() {
        guard let ch = channel, let cell = cellSize() else { return }
        let fit = Grid(cols: Int(slotSize.width / cell.width), rows: Int(slotSize.height / cell.height))
        if fit.cols >= Self.minCols && fit.rows >= Self.minRows {
            guard fit != lastFit else { return }
            lastFit = fit
            Task { await ch.control(.resize(cols: fit.cols, rows: fit.rows)) }
        } else if lastFit != nil {
            lastFit = nil
            Task { await ch.control(.unsize) } // too small to count, like a tile on the page
        }
    }

    /// The frame that holds the node's grid (larger than the slot until the node answers a shrink); the whole
    /// slot until the node has said.
    func frame(in slot: CGSize) -> CGSize {
        guard let g = grid, fontSize > 0, let cell = cellSize() else { return slot }
        return CGSize(width: CGFloat(g.cols) * cell.width + widthFix + 0.5, height: CGFloat(g.rows) * cell.height + 0.5)
    }

    /// SwiftTerm reports the grid its frame gives. When the cell estimate is off (a legacy scroller on a
    /// Mac), widen or narrow the frame by the difference so the drawn grid is the node's.
    func viewGrid(cols: Int, rows: Int) {
        guard let g = grid, let cell = cellSize(), cols != g.cols, abs(widthFix) < cell.width * 4 else { return }
        widthFix += CGFloat(g.cols - cols) * cell.width
    }

    /// The cell SwiftTerm draws: the advance of "W" and the line height of the view's font.
    private func cellSize() -> CGSize? {
        guard let font = view?.font else { return nil }
        let ct = font as CTFont
        var ch: [UniChar] = [0x57]
        var glyph: [CGGlyph] = [0]
        guard CTFontGetGlyphsForCharacters(ct, &ch, &glyph, 1) else { return nil }
        var adv = CGSize.zero
        CTFontGetAdvancesForGlyphs(ct, .horizontal, &glyph, &adv, 1)
        let h = ceil(CTFontGetAscent(ct) + CTFontGetDescent(ct) + CTFontGetLeading(ct))
        guard adv.width > 0, h > 0 else { return nil }
        return CGSize(width: adv.width, height: h)
    }
}

/// Bridges SwiftTerm's view and delegate to the controller.
final class TerminalBridge: NSObject, TerminalViewDelegate {
    let controller: TerminalController

    init(controller: TerminalController) {
        self.controller = controller
    }

    func send(source: TerminalView, data: ArraySlice<UInt8>) {
        let c = controller
        Task { @MainActor in c.keys(data) }
    }

    func sizeChanged(source: TerminalView, newCols: Int, newRows: Int) {
        let c = controller
        Task { @MainActor in c.viewGrid(cols: newCols, rows: newRows) }
    }

    func setTerminalTitle(source: TerminalView, title: String) {} // never from the tool's output
    func hostCurrentDirectoryUpdate(source: TerminalView, directory: String?) {}
    func scrolled(source: TerminalView, position: Double) {}
    func rangeChanged(source: TerminalView, startY: Int, endY: Int) {}
    func clipboardCopy(source: TerminalView, content: Data) {} // no OSC 52

    func requestOpenLink(source: TerminalView, request: TerminalLinkRequest) {
        guard !request.isExplicit, let url = URL(string: request.link), url.scheme == "https" || url.scheme == "http" else { return }
        #if os(iOS)
        UIApplication.shared.open(url)
        #elseif os(macOS)
        NSWorkspace.shared.open(url)
        #endif
    }
}

#if os(iOS)
struct TerminalHost: UIViewRepresentable {
    let controller: TerminalController
    let fontSize: CGFloat

    func makeCoordinator() -> TerminalBridge { TerminalBridge(controller: controller) }

    func makeUIView(context: Context) -> TerminalView {
        let v = TerminalView(frame: .zero, font: TerminalController.font(fontSize))
        v.terminalDelegate = context.coordinator
        v.nativeBackgroundColor = UIColor(white: 0.07, alpha: 1)
        v.nativeForegroundColor = UIColor(white: 0.88, alpha: 1)
        controller.attach(v)
        return v
    }

    func updateUIView(_ v: TerminalView, context: Context) {}
}
#elseif os(macOS)
struct TerminalHost: NSViewRepresentable {
    let controller: TerminalController
    let fontSize: CGFloat

    func makeCoordinator() -> TerminalBridge { TerminalBridge(controller: controller) }

    func makeNSView(context: Context) -> TerminalView {
        let v = TerminalView(frame: .zero, font: TerminalController.font(fontSize))
        v.terminalDelegate = context.coordinator
        v.nativeBackgroundColor = NSColor(white: 0.07, alpha: 1)
        v.nativeForegroundColor = NSColor(white: 0.88, alpha: 1)
        v.optionAsMetaKey = true
        controller.attach(v)
        return v
    }

    func updateNSView(_ v: TerminalView, context: Context) {}
}
#endif
#if os(iOS)
private extension View {
    /// The 44 pt touch target iOS asks for.
    func touchTarget() -> some View { frame(minWidth: 44, minHeight: 44).contentShape(Rectangle()) }
}
#endif
#endif
