#if os(iOS) && canImport(SwiftUI)
import SwiftUI
import OperatorCore

enum NativeTab { case pulse, nodes, review }
enum NativeRoute: Hashable { case thread(SessionRef), inspector(SessionRef), post(String), activity, mockup(String), posting(UUID), terminal(SessionRef) }

/// One presentation of the compose sheet.
struct ComposeSheet: Identifiable {
    let id = UUID()
    let quote: PostQuote?
}

/// A new post sent from the compose sheet, held until `topic.new` answers; `failure` once it has refused.
struct PostDraft {
    let text: String
    let images: [ImageAttachment]
    let quote: PostQuote?
    var failure: String?
}

/// What the shell's screens share. A class the screens observe, not a binding: a screen pushed by `navigationDestination`
/// is not redrawn when a binding from the shell changes, so a Reply that set a bound `composing` never showed its composer.
@Observable final class ShellState {
    /// A composer is open; the rail steps aside.
    var composing = false
    /// Needs You items answered here, hidden until the node drops them.
    var answered: Set<String> = []
    /// New posts whose `topic.new` has not answered, or has failed.
    var posts: [UUID: PostDraft] = [:]
    /// The post opened from Pulse, marked read again when its screen leaves the path.
    var reading: String?
}

/// The opt-in native screen for iPhone and iPad: a calm reading column with a floating glass rail.
/// A regular-width window at least 700 pt wide shows Pulse as a sidebar beside the detail column.
struct NativeShell: View {
    @Environment(AppModel.self) private var model
    @Environment(\.horizontalSizeClass) private var sizeClass
    @State private var tab = NativeTab.pulse
    @State private var path: [NativeRoute] = []
    @State private var shell = ShellState()
    /// The open compose sheet and the quote it opened with; a new value is a new sheet, so the quote is never stale.
    @State private var composeSheet: ComposeSheet?
    @State private var showQuotas = false
    @State private var width = 0.0
    @State private var insets = EdgeInsets()
    @AppStorage(Prefs.nativeShellKey) private var nativeShell = true

    private var split: Bool { sizeClass == .regular && width >= 700 }
    private var reserve: CGFloat { RailLayout(insets: insets).reserve }
    /// The whole window, status strips included, and where the detail column starts in it: the backdrop is one picture across both panes.
    private var window: CGFloat { width + insets.leading + insets.trailing }
    private var originX: CGFloat { split ? insets.leading + 340 : 0 }

    var body: some View {
        HStack(spacing: 0) {
            if split { pulse.frame(width: 340).background { BackdropBand(window: window) }.overlay { BackdropBand(strip: true, window: window) } }
            NavigationStack(path: $path) {
                root
                    .column(reserve: reserve, originX: originX, window: window)
                    .navigationDestination(for: NativeRoute.self) { route in
                        // The id makes a chat or post that replaces another a new view: it loads, and opens at its own place.
                        switch route {
                        case .thread(let ref):
                            NativeThread(ref: ref, shell: shell, inspect: { path.append(.inspector(ref)) }, quote: compose,
                                         openPost: openSource, openInspector: { path.append(.inspector($0)) }).id(ref).column(reserve: reserve, originX: originX, window: window)
                                .toolbar(.hidden, for: .navigationBar)
                        case .inspector(let ref): NativeInspector(ref: ref).column(reserve: reserve, originX: originX, window: window).toolbar(.hidden, for: .navigationBar)
                        case .post(let id):
                            NativePostView(id: id, shell: shell, opened: { path = Array(path.dropLast()) + [.thread($0)] }, quote: compose)
                                .id(id).column(reserve: reserve, originX: originX, window: window).toolbar(.hidden, for: .navigationBar)
                        case .activity: NativeActivity(open: openPost).column(reserve: reserve, originX: originX, window: window).toolbar(.hidden, for: .navigationBar)
                        case .mockup(let id): mockup(id).column(reserve: reserve, backdrop: false).toolbar(.hidden, for: .navigationBar)
                        case .posting(let id): NativePosting(id: id, shell: shell).column(reserve: reserve, originX: originX, window: window).toolbar(.hidden, for: .navigationBar)
                        case .terminal(let ref): terminal(ref).column(reserve: reserve, backdrop: false).toolbar(.hidden, for: .navigationBar)
                        }
                    }
                    .toolbar(.hidden, for: .navigationBar)
            }
        }
        .onGeometryChange(for: Double.self) { $0.size.width } action: { width = $0 }
        .onGeometryChange(for: EdgeInsets.self) { $0.safeAreaInsets } action: { insets = $0 }
        .overlay { if !shell.composing { rail.railPlacement(RailLayout(insets: insets), top: 48) } } // clear of the flag
        .overlay { flag.railPlacement(RailLayout(insets: insets), alignment: .topTrailing) }
        .onChange(of: screen, initial: true) { _, now in
            ReportPresenter.screen = now
            Trail.shared.add("screen", now)
        }
        .onDisappear { ReportPresenter.screen = "web" }
        .sheet(isPresented: $showQuotas) { QuotasSheet() }
        .sheet(item: $composeSheet) { NativeCompose(quote: $0.quote, post: post) }
        .onChange(of: model.selection, initial: true) {
            guard let ref = model.selection else { return }
            path = [.thread(ref)]
            model.selection = nil
        }
        .onChange(of: model.store.inbox.map(\.id)) { _, ids in shell.answered.formIntersection(ids) }
        .onChange(of: path) { _, now in
            guard let id = shell.reading else { return }
            let lead = model.store.topics.first { $0.id == id }.flatMap(model.store.leadRef)
            if now.contains(.post(id)) || lead.map({ now.contains(.thread($0)) }) == true { return }
            model.store.markRead(id)
            shell.reading = nil
        }
    }

    private var pulse: NativePulse {
        NativePulse(shell: shell, open: openThread, openTerminal: { push(.terminal($0)) }, openPost: openPost, quotas: { showQuotas = true },
                    activity: { push(.activity) }, compose: { composeSheet = ComposeSheet(quote: nil) },
                    chief: { openThread(VoiceSession.chief) })
    }

    private func openThread(_ ref: SessionRef) { push(.thread(ref)) }

    /// Quote opens the compose sheet with the passage.
    private func compose(_ q: PostQuote) {
        composeSheet = ComposeSheet(quote: q)
    }

    /// A quote block opens the post it came from: its thread, or the post itself while it has no lead.
    private func openSource(_ id: String) {
        if let t = model.store.topics.first(where: { $0.id == id }) { openPost(t) } else { push(.post(id)) }
    }

    /// Shows the post at once; its lead's thread replaces it when `topic.new` answers, unless the owner has moved on.
    private func post(_ d: PostDraft) {
        let id = UUID()
        shell.posts[id] = d
        push(.posting(id))
        Task {
            guard let rec = await model.store.createPost(text: d.text, images: d.images, quote: d.quote) else {
                shell.posts[id]?.failure = model.store.lastError ?? "The post was not created."
                return
            }
            shell.posts[id] = nil
            guard path.last == .posting(id) else { return }
            path.removeLast()
            openPost(rec)
        }
    }

    /// A post opens its lead's thread, or the post itself while it has no lead.
    private func openPost(_ t: TopicRecord) {
        if let was = shell.reading, was != t.id { model.store.markRead(was) }
        model.store.markRead(t.id)
        shell.reading = t.id
        if let ref = model.store.leadRef(t) { openThread(ref) } else { push(.post(t.id)) }
    }

    /// Beside the Pulse sidebar a card replaces the detail column; otherwise it stacks.
    private func push(_ r: NativeRoute) {
        if split { path = [r] } else { path.append(r) }
    }

    @ViewBuilder private var root: some View {
        switch tab {
        case .pulse:
            if split {
                EmptyState(art: .cards, title: "No post selected", message: "Pick a post from Pulse, or write a new one.",
                           newPost: { composeSheet = ComposeSheet(quote: nil) })
                    .accessibilityIdentifier("empty.detail")
            } else { pulse }
        case .review: NativeReview { path.append(.mockup($0.id)) }
        case .nodes: NativeNodesScreen(open: openThread, openTerminal: { push(.terminal($0)) })
        }
    }

    @ViewBuilder private func mockup(_ id: String) -> some View {
        if let pane = model.store.mockups.first(where: { $0.id == id }), let base = model.workspaceBase {
            switch model.mockupProxy(for: base) {
            case .success(let proxy): MockupViewer(pane: pane, base: base, proxy: proxy)
            case .failure(let e): Text(e.reason).foregroundStyle(.secondary).padding()
            }
        } else {
            EmptyState(art: .cards, title: "This mockup is closed", message: "The agent closed it.")
        }
    }

    @ViewBuilder private func terminal(_ ref: SessionRef) -> some View {
        if let row = model.store.row(ref), row.state.isLive {
            TerminalPane(ref: ref, row: row, takesKeys: true, leaves: { true })
        } else {
            EmptyState(art: .mesh, title: "This session ended", message: "Its terminal is gone.")
        }
    }

    /// The screen on top, as a report names it.
    private var screen: String {
        switch path.last {
        case nil: "\(tab)"
        case .thread(let ref): "thread \(ref)"
        case .inspector(let ref): "inspector \(ref)"
        case .post(let id): "post \(id)"
        case .activity: "activity"
        case .mockup(let id): "mockup \(id)"
        case .posting: "posting"
        case .terminal(let ref): "terminal \(ref)"
        }
    }

    /// As wide as the rail at the window's edge, so the two share a centre line; a status strip centres both.
    private var flag: some View {
        railButton("Report a problem", "flag") { NotificationCenter.default.post(name: .reportRequested, object: nil) }
            .glass(in: Circle())
            .frame(width: 44)
    }

    private var rail: some View {
        VStack(spacing: 4) {
            if !path.isEmpty { railButton("Back", "chevron.backward") { path.removeLast() } }
            railButton("Pulse", "waveform.path.ecg", active: tab == .pulse) { go(.pulse) }
            railButton("Nodes", "point.3.connected.trianglepath.dotted", active: tab == .nodes) { go(.nodes) }
                .accessibilityIdentifier("rail.nodes")
            railButton("Review", "rectangle.on.rectangle", active: tab == .review) { go(.review) }
            railButton("Voice", "mic.fill", action: voice)
            Menu {
                Button("Quotas") { showQuotas = true }
                Button("Settings") { model.showSettings = true }
                Divider()
                Button { nativeShell = false } label: { Label("Switch to Web UI", systemImage: "globe") }
                    .accessibilityIdentifier("rail.switchToWeb")
            } label: {
                Image(systemName: "ellipsis")
                    .font(.system(size: 17, weight: .regular))
                    .foregroundStyle(Color.secondary)
                    .frame(width: 44, height: 44)
                    .contentShape(Circle())
            }
            .tint(.primary)
            .accessibilityLabel("More")
        }
        .padding(.vertical, 6)
        .padding(.horizontal, RailLayout(insets: insets).side)
        .glass(in: Capsule())
    }

    private func go(_ t: NativeTab) {
        tab = t
        path = []
    }

    private func voice() {
        if case .thread(let ref)? = path.last { model.voice.open(session: ref) } else { model.voice.open() }
    }
}

func railButton(_ label: String, _ icon: String, active: Bool = false, action: @escaping () -> Void) -> some View {
    Button(action: action) {
        Image(systemName: icon)
            .font(.system(size: 17, weight: active ? .semibold : .regular))
            .foregroundStyle(active ? Color.primary : Color.secondary)
            .frame(width: 44, height: 44)
            .background(active ? Color.primary.opacity(0.14) : .clear, in: Circle())
            .contentShape(Circle())
    }
    .buttonStyle(.plain)
    .accessibilityLabel(label)
    .accessibilityAddTraits(active ? .isSelected : [])
}

/// Where a rail sits: at the right edge, or inside a trailing status strip (iPhone Duo) when one is wider than the leading inset.
struct RailLayout {
    var insets: EdgeInsets
    var tucked: Bool { insets.trailing - insets.leading >= 56 }
    /// The trailing points a column leaves for the rail.
    var reserve: CGFloat { tucked ? max(0, 64 - insets.trailing) : 48 }
    /// The capsule's padding left and right of its buttons: none at the window's edge, where it would narrow the column.
    var side: CGFloat { tucked ? 6 : 0 }
    /// The strip's status cluster, which no inset reports, ends at most 158 pt down (its ring, with the location arrow showing):
    /// the rail starts 8 pt below that.
    static let statusClearance: CGFloat = 166
    /// The strip's status cluster sits off the strip's centre; the rail follows the cluster.
    static let stripShift: CGFloat = -6
}

extension View {
    /// A rail capsule at the trailing edge, centred top to bottom below `top`; in a status strip, centred on its status cluster and below it.
    func railPlacement(_ l: RailLayout, alignment: Alignment = .trailing, top: CGFloat = 0) -> some View {
        frame(width: l.tucked ? l.insets.trailing : nil)
            .offset(x: l.tucked ? RailLayout.stripShift : 0)
            .padding(.trailing, l.tucked ? 0 : 4)
            .padding(.top, l.tucked ? RailLayout.statusClearance : top)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: alignment)
            .ignoresSafeArea(.container, edges: l.tucked ? .trailing : [])
    }

    /// One centred reading column, with `reserve` points on the trailing side for the rail, the owner's backdrop behind its header
    /// and, over its rows, the backdrop's part behind the status bar.
    func column(reserve: CGFloat, backdrop: Bool = true, originX: CGFloat = 0, window: CGFloat = 0) -> some View {
        frame(maxWidth: 680)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .padding(.trailing, reserve)
            .background { if backdrop { BackdropBand(originX: originX, window: window) } }
            .overlay { BackdropBand(art: backdrop, strip: true, originX: originX, window: window) }
    }

    /// Liquid Glass on iOS 26, the system material before it (and in an Xcode before 26).
    @ViewBuilder func glass(in shape: some Shape) -> some View {
        #if compiler(>=6.2)
        if #available(iOS 26, *) {
            glassEffect(.regular.interactive(), in: shape)
        } else {
            background(.ultraThinMaterial, in: shape)
        }
        #else
        background(.ultraThinMaterial, in: shape)
        #endif
    }

    /// A sheet is system glass on iOS 26 already; before it, the material.
    @ViewBuilder func sheetMaterial() -> some View {
        if #available(iOS 26, *) { self } else { presentationBackground(.ultraThinMaterial) }
    }
}
#endif
