#if os(iOS) && canImport(SwiftUI)
import SwiftUI
import WebKit
import Network
import OperatorCore

/// One post card of Pulse: a topic with its preview, when it was posted and, once bumped, when it was last updated.
struct PulseCard: Identifiable {
    let topic: TopicRecord
    let preview: String
    let posted: Date
    let updated: Date?
    let state: SessionState?
    let unread: Bool

    var id: String { topic.id }
    var done: Bool { topic.status == "done" }
}

fileprivate extension PulseFilter {
    var title: String {
        switch self {
        case .active: "Active"
        case .unread: "Unread"
        case .done: "Done"
        case .all: "All"
        }
    }

    var empty: (title: String, message: String) {
        switch self {
        case .active, .all: ("Nothing on the go", "Tap + to put the chief to work.")
        case .unread: ("All caught up", "No unread posts.")
        case .done: ("Nothing done yet", "Posts you mark Done land here.")
        }
    }
}

fileprivate extension OutsideWork.Kind {
    var title: String {
        switch self {
        case .overdue: "Overdue"
        case .running: "Running"
        case .waiting: "Waiting on"
        case .finished: "Finished"
        }
    }
}

/// Needs You first, oldest first, then what runs outside a turn, then the posts, the newest bump or creation first.
struct NativePulse: View {
    @Environment(AppModel.self) private var model
    let shell: ShellState
    let open: (SessionRef) -> Void
    let openTerminal: (SessionRef) -> Void
    let openPost: (TopicRecord) -> Void
    let quotas: () -> Void
    let activity: () -> Void
    let compose: () -> Void
    let chief: () -> Void

    @SceneStorage("pulse.filter") private var filter: PulseFilter = .active
    /// Cards whose `topic.done` or `topic.reopen` is in flight.
    @State private var pending: Set<String> = []
    @State private var failure: (title: String, message: String)?
    /// The Running section's clock: a wait turns overdue with no new row from the node.
    @State private var now = Date()

    private var store: MeshStore { model.store }

    private var cards: [PulseCard] {
        store.pulse(filter).map { t in
            PulseCard(topic: t, preview: store.postPreview(t), posted: WireTime.parse(t.createdAt) ?? .distantPast,
                      updated: WireTime.parse(t.bumpedAt), state: store.leadRef(t).flatMap { store.row($0)?.state },
                      unread: store.isUnread(t))
        }
    }

    /// Changes when a post may have new log lines: a post added or bumped, its lead's last message, or a change of a
    /// session bound to it.
    private var logKey: String {
        store.posts().map(store.postLogKey).joined(separator: ",")
    }

    private var peak: UsageWindow? { store.usage.flatMap(\.windows).max { $0.percent < $1.percent } }

    var body: some View {
        List {
            titleRow.pulseRow(top: 16)
            VStack(alignment: .leading, spacing: 8) {
                if filter == .active && store.connection == .live && !none {
                    Text(greeting).font(.subheadline).foregroundStyle(.secondary).accessibilityIdentifier("pulse.greeting")
                }
                ViewThatFits(in: .horizontal) {
                    chips
                    // the trailing edge fades, to say the row scrolls; the margin lets the last chip clear the fade
                    ScrollView(.horizontal) { chips }.scrollIndicators(.hidden).contentMargins(.trailing, 28, for: .scrollContent)
                        .mask(LinearGradient(stops: [.init(color: .black, location: 0.82), .init(color: .clear, location: 1)], startPoint: .leading, endPoint: .trailing))
                        .clipShape(Capsule())
                }
                .glass(in: Capsule())
            }
            .pulseRow(top: 0)
            if filter == .active {
                ForEach(needs) { item in needsRow(item).pulseRow() }
                runningSection
            }
            ForEach(cards) { card in
                Button { openPost(card.topic) } label: { cardRow(card) }.buttonStyle(.plain)
                    .accessibilityIdentifier("pulse.post.\(card.id)")
                    .accessibilityValue(value(card))
                    .disabled(pending.contains(card.id))
                    .pulseRow()
                    .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                        if !pending.contains(card.id) { statusButton(card) }
                    }
            }
            if cards.isEmpty { empty.pulseRow() }
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
        .task(id: logKey) { await store.loadTopicLogs() }
        .task {
            while !Task.isCancelled {
                now = Date()
                try? await Task.sleep(nanoseconds: 30_000_000_000)
            }
        }
        .alert(failure?.title ?? "", isPresented: Binding(get: { failure != nil }, set: { if !$0 { failure = nil } })) {
            Button("OK", role: .cancel) {}.accessibilityIdentifier("pulse.doneError")
        } message: {
            Text(failure?.message ?? "")
        }
    }

    /// No page is set. The store then holds an empty stand-in mesh that reports itself live; the demo mesh has nodes.
    private var none: Bool { model.workspaceBase == nil && store.nodes.isEmpty }

    /// Connecting is not empty: it shows no drawing, which would flash at every launch.
    @ViewBuilder private var empty: some View {
        if store.connection != .live && !none {
            Text("Connecting…").foregroundStyle(.secondary)
        } else {
            EmptyState(art: none ? .mesh : .cards, title: none ? "Not connected" : filter.empty.title,
                       message: none ? "Connect to a node in Settings." : filter.empty.message)
                .accessibilityIdentifier("pulse.empty")
        }
    }

    private func value(_ c: PulseCard) -> String {
        if pending.contains(c.id) { return c.done ? "Reopening" : "Closing" }
        return [c.unread ? "Unread" : nil, c.done ? "Done" : nil].compactMap { $0 }.joined(separator: ", ")
    }

    private var needs: [InboxItem] { store.inbox.filter { !shell.answered.contains($0.id) } }

    private var greeting: String {
        let hour = Calendar.current.component(.hour, from: now), n = needs.count
        return (hour < 12 ? "Good morning" : hour < 18 ? "Good afternoon" : "Good evening")
            + (n == 0 ? ", all clear" : n == 1 ? ", 1 needs you" : ", \(n) need you")
    }

    /// The buttons take a 44 pt tap; the negative padding keeps the row as tall as its title, as on the other tabs.
    private var titleRow: some View {
        HStack(spacing: 4) {
            Text("Pulse").font(.largeTitle.bold()).lineLimit(1).minimumScaleFactor(0.6).accessibilityIdentifier("pulse.title")
            if store.connection != .live {
                Text("Offline").font(.subheadline).foregroundStyle(.secondary)
            }
            Spacer(minLength: 0)
            HStack(spacing: 0) {
                titleButton("Chief", "person.crop.circle", action: chief)
                titleButton("Activity", "list.bullet.rectangle", action: activity)
                titleButton("New post", "plus", action: compose)
            }
            .padding(.vertical, -4)
            .glass(in: Capsule())
            if let peak {
                Button(action: quotas) {
                    Text("\(peak.percent)%").font(.subheadline.monospacedDigit().bold()).foregroundStyle(peak.level.color)
                        .dynamicTypeSize(...DynamicTypeSize.accessibility1)
                        .padding(.horizontal, 12).padding(.vertical, 6).glass(in: Capsule())
                        .frame(minWidth: 44, minHeight: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("Quotas")
                .padding(.vertical, -6)
            }
        }
    }

    private var chips: some View {
        HStack(spacing: 0) {
            ForEach(PulseFilter.allCases, id: \.self) { f in
                Button { filter = f } label: {
                    Text(f.title).font(.subheadline).fontWeight(filter == f ? .semibold : .regular)
                        .padding(.horizontal, 14).frame(minHeight: 36)
                        .background(filter == f ? Color.primary.opacity(0.14) : .clear, in: Capsule())
                        .padding(.vertical, 4)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(filter == f ? .isSelected : [])
                .accessibilityIdentifier("pulse.filter.\(f.rawValue)")
            }
        }
        .padding(.horizontal, 4)
    }

    /// Done on an open card (`topic.done`, never forced), Reopen on a done one; a refusal shows the node's message.
    private func statusButton(_ c: PulseCard) -> some View {
        let done = c.done, id = c.id
        return Button {
            pending.insert(id)
            Task {
                let ok = done ? await store.reopenTopic(id: id) : await store.closeTopic(id: id)
                pending.remove(id)
                if ok {
                    if done { store.markRead(id) }
                } else {
                    let prefix = (done ? "reopen topic " : "close topic ") + id + ": "
                    let text = store.lastError ?? ""
                    failure = (done ? "Couldn't Reopen" : "Couldn't Mark Done", text.hasPrefix(prefix) ? String(text.dropFirst(prefix.count)) : text)
                }
            }
        } label: {
            done ? Label("Reopen", systemImage: "arrow.uturn.backward") : Label("Done", systemImage: "checkmark.circle")
        }
        .tint(done ? .gray : .green)
        .accessibilityIdentifier(done ? "pulse.swipe.reopen" : "pulse.swipe.done")
    }

    private func titleButton(_ label: String, _ icon: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: icon).font(.system(size: 15, weight: .bold)).frame(width: 44, height: 44).contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    private func cardRow(_ c: PulseCard) -> some View {
        HStack(alignment: .top, spacing: 12) {
            Monogram(id: c.id, title: c.topic.title, state: c.state)
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Text(c.topic.title).font(.headline).fontWeight(c.unread ? .semibold : .regular)
                    if c.done { Label("Done", systemImage: "checkmark.circle").font(.caption).foregroundStyle(.secondary) }
                }
                if !c.preview.isEmpty { Text(Self.plainPreview(c.preview)).font(.subheadline).foregroundStyle(.secondary).lineLimit(2) }
                TimelineView(.everyMinute) { ctx in
                    HStack(spacing: 8) {
                        if pending.contains(c.id) {
                            ProgressView().controlSize(.mini)
                            Text(c.done ? "Reopening…" : "Closing…")
                        } else if c.posted != .distantPast { Text("Posted \(Self.compactAgo(c.posted, now: ctx.date))") }
                        if let u = c.updated { Text("Updated \(Self.compactAgo(u, now: ctx.date))") }
                    }
                    .font(.caption).foregroundStyle(.tertiary)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .opacity(pending.contains(c.id) ? 0.5 : c.done ? 0.75 : 1)
        .contentShape(Rectangle())
    }

    @ViewBuilder private func needsRow(_ item: InboxItem) -> some View {
        switch item {
        case .question(let ref, let row, let q):
            Button { open(ref) } label: {
                needsCard {
                    Text(row.displayTitle).font(.caption).foregroundStyle(.secondary)
                    Text(q.question).font(.body)
                }
            }
            .buttonStyle(.plain)
        case .ask(let node, let ask):
            needsCard {
                Text(ask.command ?? ask.method ?? "Ask").font(.body.monospaced())
                // side by side, or stacked where large text would break the words
                ViewThatFits(in: .horizontal) {
                    HStack { answers(ask, node: node, id: item.id) }
                    VStack(alignment: .leading) { answers(ask, node: node, id: item.id) }
                }
                .buttonStyle(.bordered)
            }
        }
    }

    @ViewBuilder private func answers(_ ask: Ask, node: String, id: String) -> some View {
        Button("Deny", role: .destructive) { settle(ask, node: node, id: id, allow: false) }
        Button("Allow") { settle(ask, node: node, id: id, allow: true) }
            .buttonStyle(.borderedProminent)
    }

    private func needsCard(@ViewBuilder _ content: () -> some View) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("Needs you").font(.caption.bold()).foregroundStyle(.orange)
            content()
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 16))
        .contentShape(Rectangle())
    }

    /// Plain rows, not `Section`s, whose headers would stick under the status bar.
    @ViewBuilder private var runningSection: some View {
        let items = store.outsideWork(now: now)
        ForEach([OutsideWork.Kind.overdue, .running, .waiting, .finished], id: \.self) { kind in
            let group = items.filter { $0.kind == kind }
            if !group.isEmpty {
                Text("\(kind.title) \(group.count)").font(.subheadline.bold()).foregroundStyle(.secondary)
                    .frame(minHeight: 32, alignment: .bottom) // with the insets fills the 44 pt minimum row, which would centre it
                    .accessibilityAddTraits(.isHeader)
                    .accessibilityIdentifier("pulse.running.heading.\(kind)")
                    .pulseRow()
                ForEach(group) { outsideRow($0).pulseRow(bottom: $0.id == items.last?.id ? 16 : 6) }
            }
        }
    }

    private func outsideRow(_ w: OutsideWork) -> some View {
        let command = w.kind == .running || w.kind == .finished
        let what = command ? w.what.split(whereSeparator: \.isWhitespace).joined(separator: " ") : Self.plainPreview(w.what)
        let age = ageText(w), place = " · \(Self.plainPreview(w.title)) · \(w.ref)"
        let ageLine = w.kind == .overdue ? Text(age).fontWeight(.semibold).foregroundStyle(Color.primary) : Text(age)
        return Button { store.row(w.ref)?.isTerminal == true ? openTerminal(w.ref) : open(w.ref) } label: {
            VStack(alignment: .leading, spacing: 2) {
                Text(what).font(.subheadline).lineLimit(2)
                (ageLine + Text(place)).font(.caption).foregroundStyle(.secondary).lineLimit(2)
            }
            .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(what), \(age)\(place)")
        .accessibilityIdentifier("pulse.running.\(w.id)")
    }

    private func ageText(_ w: OutsideWork) -> String {
        let ago = Self.compactAgo(w.at, now: now)
        switch w.kind {
        case .running: return ago
        case .finished: return ago == "now" ? "finished now" : "finished \(ago) ago"
        case .overdue: return "overdue \(Self.compactAgo(w.until ?? w.at, now: now))"
        case .waiting:
            let until = w.until ?? w.at
            return (w.at < until ? "\(ago) · " : "") + "until \(until.formatted(date: .omitted, time: .shortened))"
        }
    }

    /// The text with its inline Markdown marks dropped: code, emphasis, and links as their text.
    static func plainPreview(_ s: String) -> String {
        let options = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        guard let a = try? AttributedString(markdown: s, options: options) else { return s }
        return String(a.characters)
    }

    /// `now`, then rounded minutes (`4m`, at most `59m`), then whole hours (`2h`), then whole days (`3d`).
    static func compactAgo(_ at: Date, now: Date) -> String {
        let s = now.timeIntervalSince(at)
        if s < 30 { return "now" }
        if s < 3_600 { return "\(min(59, Int((s / 60).rounded())))m" }
        if s < 86_400 { return "\(Int(s) / 3_600)h" }
        return "\(Int(s) / 86_400)d"
    }

    /// Hides the card at the tap and brings it back if the call fails.
    private func settle(_ ask: Ask, node: String, id: String, allow: Bool) {
        shell.answered.insert(id)
        Task {
            let done = await (allow ? store.allow(ask, node: node) : store.deny(ask, node: node))
            if !done { shell.answered.remove(id) }
        }
    }
}

extension UsageWindow.Level {
    var color: Color { self == .crit ? .red : self == .warn ? .orange : .green }
}

/// A round letter avatar, its colour stable per id, with a dot for a session that needs the owner or is working.
struct Monogram: View {
    let id: String
    let title: String
    let state: SessionState?

    private var fill: Color {
        let palette: [Color] = [.blue, .purple, .pink, .teal, .indigo, .brown]
        return palette[id.unicodeScalars.reduce(0) { $0 + Int($1.value) } % palette.count]
    }

    private var dot: Color? {
        switch state {
        case .needsYou?: return .orange
        case .busy?, .running?, .starting?: return .green
        case .stalled?: return .yellow
        default: return nil
        }
    }

    var body: some View {
        Text(String(title.prefix(1)).uppercased()).font(.system(size: 15, weight: .semibold)).foregroundStyle(.white)
            .frame(width: 32, height: 32).background(fill, in: Circle())
            .overlay(alignment: .bottomTrailing) { if let dot { Circle().fill(dot).frame(width: 8, height: 8) } }
            .accessibilityHidden(true)
    }
}

/// Each tool's quota windows as bars with their reset times.
struct QuotasSheet: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        TimelineView(.everyMinute) { ctx in
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    if model.store.usage.isEmpty { Text("No quota readings yet.").foregroundStyle(.secondary) }
                    ForEach(model.store.usage) { reading in
                        Text(reading.displayLabel).font(.headline)
                        ForEach(reading.windows) { w in
                            HStack {
                                Text(w.displayLabel)
                                Spacer()
                                Text("\(w.percent)%").monospacedDigit()
                            }
                            ProgressView(value: Double(w.percent), total: 100).tint(w.level.color)
                            if let s = w.resets(now: ctx.date) { Text(s).font(.caption).foregroundStyle(.secondary) }
                        }
                    }
                }
                .padding()
            }
        }
        .presentationDetents([.medium])
        .sheetMaterial()
    }
}

/// What is running, by topic or by node, and the chief's active goals.
struct NativeNodesScreen: View {
    private enum Side { case topics, nodes, goals }

    @Environment(AppModel.self) private var model
    let open: (SessionRef) -> Void
    let openTerminal: (SessionRef) -> Void
    @State private var side = Side.topics
    @State private var goals: [Goal]?
    @State private var goalsError: String?

    var body: some View {
        // Topics and Nodes follow live streams; only Goals is read on demand.
        if side == .goals { list.refreshable { await loadGoals() } } else { list }
    }

    private var list: some View {
        let live = model.store.connection == .live
        return ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                Text("Nodes").font(.largeTitle.bold())
                Picker("Show", selection: $side) {
                    Text("Topics").tag(Side.topics)
                    Text("Nodes").tag(Side.nodes)
                    Text("Goals").tag(Side.goals)
                }
                .pickerStyle(.segmented)
                switch side {
                case .topics: NativeTopics(open: open, openTerminal: openTerminal)
                case .nodes: NativeNodes(open: open, openTerminal: openTerminal)
                case .goals:
                    NativeGoals(goals: goals, error: goalsError, live: live)
                        .task(id: live) { if live { await loadGoals() } }
                }
            }
            .padding()
        }
    }

    /// A failed load keeps the goals already shown.
    private func loadGoals() async {
        let loaded = await model.store.goals()
        if Task.isCancelled { return }
        if let loaded { goals = loaded }
        let text = model.store.lastError ?? "The goals did not load."
        goalsError = loaded == nil ? (text.hasPrefix("goals: ") ? String(text.dropFirst("goals: ".count)) : text) : nil
    }
}

/// The chief's active goals, oldest first as the node lists them; read-only.
private struct NativeGoals: View {
    let goals: [Goal]?
    let error: String?
    let live: Bool

    var body: some View {
        TimelineView(.everyMinute) { ctx in
            VStack(alignment: .leading, spacing: 16) {
                if let error { Text(error).foregroundStyle(.red).accessibilityIdentifier("goals.error") }
                ForEach(goals ?? []) { g in
                    VStack(alignment: .leading, spacing: 2) {
                        Text(g.text)
                        Text([g.id, WireTime.parse(g.createdAt).map { NativePulse.compactAgo($0, now: ctx.date) }].compactMap { $0 }.joined(separator: " · "))
                            .font(.caption).foregroundStyle(.secondary)
                    }
                    .accessibilityElement(children: .combine)
                    .accessibilityIdentifier("goals.goal.\(g.id)")
                }
                if error == nil, goals?.isEmpty != false {
                    if goals != nil {
                        EmptyState(art: .cards, title: "No active goals", message: "Goals you give the chief show up here.")
                            .accessibilityIdentifier("goals.empty")
                    } else {
                        Text(live ? "Loading…" : "Connecting…").foregroundStyle(.secondary).accessibilityIdentifier("goals.loading")
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}

/// The open topics with their live sessions, those that need the owner first; quiet topics and sessions in no topic start collapsed.
struct NativeTopics: View {
    @Environment(AppModel.self) private var model
    let open: (SessionRef) -> Void
    let openTerminal: (SessionRef) -> Void

    private var store: MeshStore { model.store }

    var body: some View {
        let s = store.topicSections()
        section("Needs you", s.needsYou)
        section("Working", s.working)
        if !s.quiet.isEmpty {
            DisclosureGroup {
                VStack(alignment: .leading, spacing: 16) { ForEach(s.quiet, content: topic) }
            } label: { heading("Quiet", s.quiet.count).accessibilityIdentifier("topics.quiet") }
        }
        if !s.loose.isEmpty {
            DisclosureGroup {
                ForEach(s.loose, id: \.ref) { sessionRow($0.ref, $0.row, name: $0.row.displayTitle) }
            } label: { heading("No topic", s.loose.count).accessibilityIdentifier("topics.notopic") }
        }
        if s.needsYou.isEmpty && s.working.isEmpty && s.quiet.isEmpty && s.loose.isEmpty {
            if store.connection == .live {
                EmptyState(art: .mesh, title: "All quiet", message: "No open topics.")
            } else { Text("Connecting…").foregroundStyle(.secondary) }
        }
    }

    @ViewBuilder private func section(_ title: String, _ groups: [SessionGroup]) -> some View {
        if !groups.isEmpty {
            Text(title).font(.subheadline.bold()).foregroundStyle(.secondary)
            ForEach(groups, content: topic)
        }
    }

    private func heading(_ title: String, _ count: Int) -> some View {
        Text("\(title) \(count)").font(.subheadline.bold()).foregroundStyle(Color.secondary) // plain .secondary is a shade of the disclosure button's blue
            .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
    }

    private func topic(_ g: SessionGroup) -> some View {
        let record = store.topics.first { $0.id == g.id }
        return VStack(alignment: .leading, spacing: 4) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                if let issue = record.flatMap(issueLabel) { Text(issue).font(.subheadline).foregroundStyle(.secondary) }
                Text(g.title).font(.headline).lineLimit(2)
                Spacer(minLength: 0)
                Text(g.sessions.count == 1 ? "1 agent" : "\(g.sessions.count) agents")
                    .font(.caption.monospacedDigit()).foregroundStyle(.secondary).fixedSize()
            }
            .opacity(g.sessions.isEmpty ? 0.6 : 1)
            .accessibilityElement(children: .combine)
            .accessibilityIdentifier("topics.topic.\(g.id)")
            VStack(alignment: .leading, spacing: 8) {
                ForEach(g.sessions, id: \.ref) { s in
                    let lead = s.row.leadOf == g.id || record.flatMap(store.leadRef) == s.ref
                    sessionRow(s.ref, s.row, name: lead ? "Lead" : store.participantLabel("\(s.ref)"))
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    /// `AB#7` for an Azure DevOps work item, `#7` for any other tracker's issue.
    private func issueLabel(_ t: TopicRecord) -> String? {
        let links = store.issueLinks
        let template = (t.project.map { links.templates[$0.lowercased()] } ?? links.chief) ?? ""
        return t.issue.map { (template.contains("/_workitems/") ? "AB#" : "#") + "\($0)" }
    }

    private func sessionRow(_ ref: SessionRef, _ row: SessionRow, name: String) -> some View {
        let last = row.isTerminal ? row.lastLine ?? "" : NativePulse.plainPreview(row.lastLine ?? "")
        let word = Text(stateWord(row.state)), needs = row.state == .needsYou
        let place = [ref.node, row.isTerminal ? "terminal" : row.model].compactMap { $0 }.joined(separator: " · ")
        return Button { row.isTerminal ? openTerminal(ref) : open(ref) } label: {
            HStack(spacing: 12) {
                Monogram(id: ref.description, title: name, state: row.state)
                VStack(alignment: .leading, spacing: 2) {
                    Text(name).lineLimit(1)
                    ((needs ? word.fontWeight(.semibold).foregroundStyle(Color.primary) : word) + Text(" · " + place))
                        .font(.caption).foregroundStyle(.secondary).lineLimit(1)
                    if !last.isEmpty { Text(last).font(.subheadline).foregroundStyle(.secondary).lineLimit(1) }
                }
                Spacer(minLength: 0)
            }
            .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("topics.session.\(ref)")
    }

    private func stateWord(_ s: SessionState) -> String {
        switch s {
        case .needsYou: "Needs you"
        case .busy: "Working"
        case .attached: "In terminal"
        default: s.raw.capitalized
        }
    }
}

/// Every node with its live sessions, as the page's Mesh grid lists them; a session row opens its Thread, or its terminal.
struct NativeNodes: View {
    @Environment(AppModel.self) private var model
    let open: (SessionRef) -> Void
    let openTerminal: (SessionRef) -> Void

    private var store: MeshStore { model.store }

    /// `local` first, then by name; a node whose host is online and top-level sits right after the host, nested.
    private var ordered: [(node: NodeInfo, nested: Bool)] {
        let nodes = store.nodes
        let hosted = { (n: NodeInfo) in nodes.contains { $0.name == n.parent && $0.online && $0.parent == nil } }
        let byName = { (a: NodeInfo, b: NodeInfo) in a.name != b.name && (a.name == "local" || (b.name != "local" && a.name < b.name)) }
        return nodes.filter { !hosted($0) }.sorted(by: byName).flatMap { host in
            [(host, false)] + nodes.filter { $0.parent == host.name && hosted($0) }.sorted(by: byName).map { ($0, true) }
        }
    }

    var body: some View {
        let live = Dictionary(store.groupsByNode().map { ($0.id, $0.sessions.filter { $0.row.state.isLive }) }) { a, _ in a }
        LazyVStack(alignment: .leading, spacing: 4) {
            ForEach(ordered, id: \.node.name) { item in
                let sessions = live[item.node.name] ?? []
                VStack(alignment: .leading, spacing: 4) {
                    nodeRow(item.node, count: sessions.count)
                    ForEach(sessions, id: \.ref) { sessionRow($0.ref, $0.row) }
                }
                .padding(.leading, item.nested ? 16 : 0)
                .padding(.top, 12)
            }
            if store.nodes.isEmpty {
                if store.connection == .live {
                    EmptyState(art: .mesh, title: "No nodes", message: "Nodes show up here when they join.")
                } else { Text("Connecting…").foregroundStyle(.secondary) }
            }
        }
    }

    private func nodeRow(_ n: NodeInfo, count: Int) -> some View {
        HStack(spacing: 8) {
            Circle().fill(n.online ? Color.green : Color.secondary).frame(width: 8, height: 8)
            Text(n.name).font(.headline).lineLimit(1).truncationMode(.tail)
            Text(n.kind).font(.caption).foregroundStyle(.secondary)
                .padding(.horizontal, 6).padding(.vertical, 2).background(.quaternary, in: Capsule())
            if !n.online { Text("offline").font(.caption).foregroundStyle(.secondary) }
            Spacer(minLength: 0)
            Text("\(count)").font(.caption.monospacedDigit()).foregroundStyle(.secondary)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(n.name), \(n.kind), \(n.online ? "online" : "offline"), \(count) live")
        .accessibilityIdentifier("node.\(n.name)")
    }

    private func sessionRow(_ ref: SessionRef, _ row: SessionRow) -> some View {
        let title = NativePulse.plainPreview(row.displayTitle)
        return Button { row.isTerminal ? openTerminal(ref) : open(ref) } label: {
            HStack(spacing: 12) {
                Monogram(id: ref.description, title: title, state: row.state)
                VStack(alignment: .leading, spacing: 2) {
                    Text(title).lineLimit(1).truncationMode(.tail)
                    Text(row.isTerminal ? "terminal" : NativePulse.plainPreview(row.lastLine ?? ""))
                        .font(.subheadline).foregroundStyle(.secondary).lineLimit(1)
                }
                Spacer(minLength: 0)
            }
            .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("nodes.session.\(ref)")
    }
}

/// The open mockups, by title.
struct NativeReview: View {
    @Environment(AppModel.self) private var model
    let open: (MockupPane) -> Void

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 12) {
                Text("Review").font(.largeTitle.bold())
                ForEach(model.store.mockups.sorted { $0.title < $1.title }) { pane in
                    Button { open(pane) } label: {
                        Text(pane.title).font(.headline).frame(maxWidth: .infinity, alignment: .leading)
                    }
                    .buttonStyle(.plain)
                }
                if model.store.mockups.isEmpty { EmptyState(art: .cards, title: "Nothing to review", message: "Mockups an agent opens show up here.") }
            }
            .padding()
        }
    }
}

/// One mockup in a web view that stays inside it, through the tailnet proxy when the page needs one.
struct MockupViewer: UIViewRepresentable {
    let pane: MockupPane
    let base: URL
    let proxy: TailnetMockupProxy?

    func makeCoordinator() -> Coordinator { Coordinator(pane: pane, base: base) }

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
        let web = WKWebView(frame: .zero, configuration: config)
        web.navigationDelegate = context.coordinator
        if let url = pane.documentURL(base: base) { web.load(URLRequest(url: url)) }
        return web
    }

    func updateUIView(_ web: WKWebView, context: Context) {}

    @MainActor
    final class Coordinator: NSObject, WKNavigationDelegate {
        let pane: MockupPane
        let base: URL

        init(pane: MockupPane, base: URL) {
            self.pane = pane
            self.base = base
        }

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction) async -> WKNavigationActionPolicy {
            guard let url = action.request.url, pane.allows(url, base: base) else { return .cancel }
            return .allow
        }
    }
}
private extension View {
    /// A plain List row: no separator, no row background, the column's 16 pt side padding.
    func pulseRow(top: CGFloat = 6, bottom: CGFloat = 6) -> some View {
        listRowSeparator(.hidden).listRowBackground(Color.clear)
            .listRowInsets(EdgeInsets(top: top, leading: 16, bottom: bottom, trailing: 16))
    }
}
#endif
