import Foundation
import Observation

/// Something the owner should look at: a session's question or a chief's ask.
public enum InboxItem: Sendable, Equatable, Identifiable {
    case question(SessionRef, SessionRow, Question)
    case ask(node: String, Ask)

    public var id: String {
        switch self {
        case .question(let ref, _, let q): return "q:\(ref)/\(q.id)"
        case .ask(let node, let a): return "a:\(node)/\(a.id)"
        }
    }

    public var askedAt: Date {
        switch self {
        case .question(_, _, let q): return WireTime.parse(q.askedAt) ?? .distantPast
        case .ask(_, let a): return WireTime.parse(a.askedAt) ?? .distantPast
        }
    }
}

/// A message the owner sent that the transcript does not hold yet (the page's italic copy).
public struct PendingSend: Sendable, Equatable, Identifiable {
    public enum Status: Sendable, Equatable {
        case sending, queued
        /// The socket went down while the send was out: the node may hold it. The transcript read after the
        /// reconnect settles it if it arrived; otherwise it stays, for Retry. The page API has no client id to dedupe on.
        case interrupted
        case failed(String)
    }

    public let id: UUID
    public let text: String
    public let images: [ImageAttachment]
    public var status: Status
    /// The last transcript entry held when it was sent; only a later entry can be its echo.
    public var base = 0
    /// The node took it; with `psGen`, the ps count then, so a later idle ps can settle it.
    var accepted = false
    var psGen = 0

    public init(id: UUID, text: String, images: [ImageAttachment] = [], status: Status) {
        self.id = id
        self.text = text
        self.images = images
        self.status = status
    }

    public var isFailed: Bool {
        if case .failed = status { return true }
        return false
    }
}

public struct SessionGroup: Sendable, Equatable, Identifiable {
    public var id: String
    public var title: String
    public var sessions: [(ref: SessionRef, row: SessionRow)]

    public static func == (a: SessionGroup, b: SessionGroup) -> Bool {
        a.id == b.id && a.title == b.title && a.sessions.map(\.ref) == b.sessions.map(\.ref) && a.sessions.map(\.row) == b.sessions.map(\.row)
    }
}

/// The open topics by what they need, and the live sessions in none of them.
public struct TopicSections {
    public var needsYou: [SessionGroup] = []
    public var working: [SessionGroup] = []
    public var quiet: [SessionGroup] = []
    public var loose: [(ref: SessionRef, row: SessionRow)] = []
}

/// One thing that runs or is waited on outside a session's turn.
public struct OutsideWork: Identifiable, Equatable, Sendable {
    public enum Kind: Int, Sendable { case overdue, running, waiting, finished }

    public var kind: Kind
    public var ref: SessionRef
    public var title: String
    public var what: String
    /// When it began, or ended for finished; a wait with no `since` has its `until`. The sort key.
    public var at: Date
    public var until: Date?

    public var id: String { "\(ref).\(kind)" }
}

/// The app's model of the mesh, kept current from the page's streams.
///
/// It follows `nodes` and one `changes` stream per online node; a `status` change refreshes that node's
/// `ps`, and a `transcript` change refreshes an open session's transcript. Nothing polls while idle.
@MainActor
@Observable
public final class MeshStore {
    public enum Connection: Sendable, Equatable {
        case idle, connecting, live
        case lost(String)
    }

    public private(set) var connection: Connection = .idle
    public private(set) var nodes: [NodeInfo] = []
    public private(set) var sessions: [String: [SessionRow]] = [:]
    public private(set) var asks: [String: [Ask]] = [:]
    public private(set) var topics: [TopicRecord] = []
    /// The local node's quota windows per tool, as of the last `usage` event; kept through a reconnect.
    public private(set) var usage: [UsageReading] = []
    /// The page's open mockup panes, as of the last `mockups` event.
    public private(set) var mockups: [MockupPane] = []
    /// Where issue references link, read once per connection; kept through a reconnect.
    public private(set) var issueLinks = IssueLinks()
    public private(set) var transcripts: [SessionRef: [TranscriptEntry]] = [:]
    public private(set) var subagents: [SessionRef: [String: SubagentSummary]] = [:]
    public private(set) var pending: [SessionRef: [PendingSend]] = [:]
    /// The live tail of the reply being written, per open session, as the last transcript read gave it.
    public private(set) var streaming: [SessionRef: String] = [:]
    /// The `message` lines of each post's log, oldest first, as `loadTopicLogs` last read them.
    public private(set) var topicLogs: [String: [TopicLogLine]] = [:]
    @ObservationIgnored private var logLast: [String: Int] = [:] // topic -> last log line read
    @ObservationIgnored private var readingLogs: Bool?           // nil: idle; true: another read is due
    private var psGen: [String: Int] = [:]
    /// Sessions with an interrupted send waiting for the post-reconnect transcript read to settle it.
    public private(set) var settling: Set<SessionRef> = []
    public var lastError: String?
    /// The page refused the credential (401). The store does not retry; the app signs in or pairs again, then calls `start`.
    public private(set) var credentialRefused = false

    /// Per-session Chat | Terminal choice; held here so it outlives any one view.
    public var terminalViews: TerminalViewSet
    /// What the owner typed and has not sent, per session; held here so moving, closing or switching a pane keeps it.
    public private(set) var drafts: [SessionRef: String] = [:]
    public let connector: FrameConnector
    @ObservationIgnored private var api: OperatorAPI?
    @ObservationIgnored private var tasks: [String: Task<Void, Never>] = [:]
    @ObservationIgnored private var refreshing: [String: Bool] = [:] // node -> another refresh is due
    @ObservationIgnored private var open: [SessionRef: Int] = [:] // ref -> views showing it
    @ObservationIgnored private var reading: [SessionRef: Bool] = [:] // ref -> another read is due
    @ObservationIgnored var imageCache = ImageCache(limit: 32 << 20)
    @ObservationIgnored private var callCache: [DetailKey: ToolCallDetails] = [:]
    @ObservationIgnored private var slashHints: [SessionRef: [SlashCommand]] = [:]
    static let callCacheLimit = 500
    @ObservationIgnored private var backoff: Double = 1
    @ObservationIgnored private var generation = 0
    @ObservationIgnored private let defaults: UserDefaults

    public init(connector: FrameConnector, defaults: UserDefaults = .standard) {
        self.defaults = defaults
        self.terminalViews = TerminalViewSet.load(defaults)
        self.postRead = defaults.dictionary(forKey: Self.postReadKey) as? [String: String] ?? [:]
        self.connector = connector
    }

    public func setTerminal(_ ref: SessionRef, on: Bool) {
        terminalViews.set(ref, on: on)
        terminalViews.save(defaults)
    }

    public func reconcileTerminal(_ ref: SessionRef) {
        let online = nodes.first { $0.name == ref.node }?.online ?? false
        if terminalViews.reconcile(ref, row: row(ref), nodeOnline: online) { terminalViews.save(defaults) }
    }

    // MARK: derived

    public var inbox: [InboxItem] {
        var items: [InboxItem] = []
        for (node, rows) in sessions {
            for row in rows where row.state.isLive {
                for q in row.questions ?? row.latestQuestion.map({ [$0] }) ?? [] {
                    items.append(.question(SessionRef(node: node, name: row.name), row, q))
                }
            }
        }
        for (node, list) in asks {
            items += list.map { .ask(node: node, $0) }
        }
        return items.sorted { $0.askedAt < $1.askedAt }
    }

    /// What goes on outside a turn in the live sessions of the nodes that are up: overdue, running, waiting, finished, the oldest first in each.
    public func outsideWork(now: Date = Date()) -> [OutsideWork] {
        var items: [OutsideWork] = []
        for node in nodes where node.online {
            for row in sessions[node.name] ?? [] where row.state.isLive {
                let ref = SessionRef(node: node.name, name: row.name)
                if let run = row.run, let at = WireTime.parse(run.endedAt ?? run.since) {
                    items.append(OutsideWork(kind: run.endedAt == nil ? .running : .finished, ref: ref, title: row.displayTitle,
                                             what: run.command.isEmpty ? "background process" : run.command, at: at))
                }
                if let wait = row.waiting, let until = WireTime.parse(wait.until) {
                    items.append(OutsideWork(kind: until > now ? .waiting : .overdue, ref: ref, title: row.displayTitle,
                                             what: wait.what, at: WireTime.parse(wait.since) ?? until, until: until))
                }
            }
        }
        return items.sorted { ($0.kind.rawValue, $0.at, $0.id) < ($1.kind.rawValue, $1.at, $1.id) }
    }

    public func row(_ ref: SessionRef) -> SessionRow? {
        sessions[ref.node]?.first { $0.name == ref.name }
    }

    /// Live sessions grouped by topic, as the page's By topic view; the rest under "No topic".
    public func groupsByTopic() -> [SessionGroup] {
        var topicByID: [String: TopicRecord] = [:]
        var topicByLead: [String: String] = [:]
        var byTopic: [String: [(SessionRef, SessionRow)]] = [:]
        for t in topics {
            topicByID[t.id] = t
            if t.status == "open" {
                byTopic[t.id] = []
                if let lead = t.lead, !lead.isEmpty {
                    topicByLead[lead] = t.id
                }
            }
        }
        for node in nodeOrder() {
            for row in sessions[node] ?? [] where row.state.isLive {
                let tid: String
                if let leadOf = row.leadOf, !leadOf.isEmpty {
                    tid = leadOf
                } else if let t = row.topic, !t.isEmpty {
                    tid = t
                } else if node == "local", let mapped = topicByLead[row.name] {
                    tid = mapped
                } else {
                    tid = ""
                }
                byTopic[tid, default: []].append((SessionRef(node: node, name: row.name), row))
            }
        }
        var groups: [SessionGroup] = []
        for (topic, members) in byTopic where !topic.isEmpty {
            let lead = members.first { $0.1.leadOf == topic || $0.1.role == "chief" }
            let title: String
            if let recTitle = topicByID[topic]?.title, !recTitle.isEmpty {
                title = recTitle
            } else {
                title = lead?.1.displayTitle ?? "Topic \(topic.prefix(6))"
            }
            groups.append(SessionGroup(id: topic, title: title,
                                       sessions: Self.topicOrdered(members, topic: topic, leadName: topicByID[topic]?.lead)))
        }
        groups.sort { (a, b) in
            let ra = a.sessions.map(\.row.state.rank).min() ?? 9, rb = b.sessions.map(\.row.state.rank).min() ?? 9
            return ra != rb ? ra < rb : a.title < b.title
        }
        if let loose = byTopic[""], !loose.isEmpty {
            groups.append(SessionGroup(id: "", title: "No topic", sessions: loose.sorted(by: Self.order)))
        }
        return groups
    }

    /// `groupsByTopic()` split by need, in its order. A terminal left open does not make a topic working.
    public func topicSections() -> TopicSections {
        let open = Dictionary(topics.filter { $0.status == "open" }.map { ($0.id, $0) }) { a, _ in a }
        let asked = Set(asks.values.joined().compactMap(\.topic))
        var out = TopicSections()
        for g in groupsByTopic() {
            let rows = g.sessions.map(\.row)
            if open[g.id] == nil {
                out.loose += g.sessions
            } else if open[g.id]?.waitingOnOwner == true || asked.contains(g.id)
                        || rows.contains(where: { $0.state == .needsYou || $0.latestQuestion != nil || $0.questions?.isEmpty == false }) {
                out.needsYou.append(g)
            } else if rows.contains(where: { [.busy, .starting, .stalled].contains($0.state) }) {
                out.working.append(g)
            } else {
                out.quiet.append(g)
            }
        }
        return out
    }

    /// Every session under its node, live first.
    public func groupsByNode() -> [SessionGroup] {
        nodeOrder().compactMap { node in
            let rows = (sessions[node] ?? []).map { (ref: SessionRef(node: node, name: $0.name), row: $0) }
            guard !rows.isEmpty else { return nil }
            return SessionGroup(id: node, title: node, sessions: rows.sorted(by: Self.order))
        }
    }

    /// The topic lead first, then the rest most recently active first (last message, else state change).
    static func topicOrdered(_ members: [(ref: SessionRef, row: SessionRow)], topic: String, leadName: String?) -> [(ref: SessionRef, row: SessionRow)] {
        func isLead(_ m: (ref: SessionRef, row: SessionRow)) -> Bool {
            m.row.leadOf == topic || m.row.role == "chief" || (m.ref.node == "local" && m.row.name == leadName)
        }
        func activity(_ r: SessionRow) -> Date { WireTime.parse(r.lastMessageAt) ?? WireTime.parse(r.since) ?? .distantPast }
        let keyed = members.map { (m: $0, lead: isLead($0), at: activity($0.row)) }
        return keyed.sorted { a, b in
            if a.lead != b.lead { return a.lead }
            return a.at != b.at ? a.at > b.at : a.m.row.displayTitle < b.m.row.displayTitle
        }.map(\.m)
    }

    private static func order(_ a: (ref: SessionRef, row: SessionRow), _ b: (ref: SessionRef, row: SessionRow)) -> Bool {
        let ra = a.row.state.rank, rb = b.row.state.rank
        return ra != rb ? ra < rb : a.row.displayTitle < b.row.displayTitle
    }

    private func nodeOrder() -> [String] {
        let known = nodes.map(\.name)
        return known + sessions.keys.filter { !known.contains($0) }.sorted()
    }

    // MARK: connection

    public func start() {
        guard connection == .idle || isLost else { return }
        credentialRefused = false
        generation += 1
        let gen = generation
        connection = .connecting
        tasks["connect"] = Task { await self.connect(gen) }
    }

    private var isLost: Bool {
        if case .lost = connection { return true }
        return false
    }

    /// Drops the socket, as the app going to the background does. `start` reconnects and reads everything again.
    public func stop() {
        generation += 1
        for t in tasks.values { t.cancel() }
        tasks = [:]
        let api = self.api
        self.api = nil
        Task { await api?.client.close() }
        connection = .idle
    }

    private func connect(_ gen: Int) async {
        do {
            let conn = try await connector.connect()
            let client = PageClient(connection: conn) { [weak self] err in
                Task { @MainActor in self?.dropped(gen, err) }
            }
            await client.start()
            guard gen == generation else { return await client.close() }
            Trail.shared.onScreen = { [weak client] word in Task { await client?.countScreen(word) } }
            let api = OperatorAPI(client: client)
            self.api = api
            let first = try await api.nodes()
            guard gen == generation else { return }
            connection = .live
            backoff = 1
            apply(nodes: first)
            for ref in Set(open.keys).union(settling) { Task { await self.loadTranscript(ref) } } // what landed while the socket was down
            tasks["nodes"] = Task { await self.followNodes(api, gen) }
            tasks["usage"] = Task { await self.followUsage(api, gen) }
            tasks["mockups"] = Task { await self.followMockups(api, gen) }
            tasks["issueLinks"] = Task { await self.loadIssueLinks(api, gen) }
        } catch {
            dropped(gen, error)
        }
    }

    private func dropped(_ gen: Int, _ err: Error?) {
        guard gen == generation else { return }
        generation += 1
        for t in tasks.values { t.cancel() }
        tasks = [:]
        api = nil
        for (ref, list) in pending {
            var hasInterrupted = false
            pending[ref] = list.map { p in
                var p = p
                if p.status == .sending { p.status = .interrupted }
                if p.status == .interrupted { hasInterrupted = true }
                return p
            }
            if hasInterrupted { settling.insert(ref) }
        }
        connection = .lost(err?.localizedDescription ?? "connection lost")
        if (err as? ClientError) == .unauthorized {
            credentialRefused = true
            return
        }
        let wait = backoff
        backoff = min(backoff * 2, 30)
        tasks["retry"] = Task {
            try? await Task.sleep(nanoseconds: UInt64(wait * 1e9))
            guard !Task.isCancelled else { return }
            self.start()
        }
    }

    private func followNodes(_ api: OperatorAPI, _ gen: Int) async {
        do {
            for try await list in await api.followNodes() {
                guard gen == generation else { return }
                apply(nodes: list)
            }
        } catch {
            // The socket's own drop reconnects; a refused follow leaves the first list.
        }
    }

    private func followUsage(_ api: OperatorAPI, _ gen: Int) async {
        do {
            for try await tools in await api.followUsage() {
                guard gen == generation else { return }
                usage = tools
            }
        } catch {
            // The socket's own drop reconnects and follows again; a page without `usage` leaves the last reading.
        }
    }

    private func followMockups(_ api: OperatorAPI, _ gen: Int) async {
        do {
            for try await ev in await api.followMockups() {
                guard gen == generation else { return }
                mockups = ev.panes
            }
        } catch {
            // The socket's own drop reconnects and follows again; a page without `mockups` leaves none.
        }
    }

    /// A page that does not answer leaves the last links; they are not worth an error on screen.
    private func loadIssueLinks(_ api: OperatorAPI, _ gen: Int) async {
        guard let r = try? await api.projectsResult(), gen == generation else { return }
        issueLinks = IssueLinks(templates: Dictionary(r.projects.map { ($0.name, $0.issueURL ?? "") }, uniquingKeysWith: { a, _ in a }),
                                chief: r.chiefIssueURL)
    }

    private func apply(nodes list: [NodeInfo]) {
        nodes = list
        guard let api else { return }
        for n in list where n.online && tasks["changes:\(n.name)"] == nil {
            let gen = generation
            tasks["changes:\(n.name)"] = Task { await self.followChanges(api, node: n.name, gen) }
        }
        for n in list where !n.online {
            tasks.removeValue(forKey: "changes:\(n.name)")?.cancel()
        }
    }

    private func followChanges(_ api: OperatorAPI, node: String, _ gen: Int) async {
        do {
            for try await change in await api.changes(node: node) {
                guard gen == generation else { return }
                switch change {
                case .sync, .status:
                    refresh(node: node)
                case .transcript(let name):
                    // A Thread opened on the alias `chief` follows the root chief, whose events carry its real name.
                    let changed = row(SessionRef(node: node, name: name))
                    let root = changed?.role == "chief" && (changed?.leadOf ?? "").isEmpty
                    for ref in open.keys where ref.node == node && (ref.name == name || (root && ref.name == "chief")) {
                        await loadTranscript(ref)
                    }
                case .other:
                    break
                }
            }
        } catch {
            // An older node without `changes`, or a peer that dropped: read ps once.
            refresh(node: node)
        }
        tasks["changes:\(node)"] = nil
    }

    /// Reads a node's `ps` (and the asks of the local node). Coalesces: one read in flight per node, and at most one more after it.
    public func refresh(node: String) {
        if refreshing[node] != nil {
            refreshing[node] = true
            return
        }
        refreshing[node] = false
        Task {
            defer {
                let again = refreshing[node] == true
                refreshing[node] = nil
                if again { refresh(node: node) }
            }
            guard let api else { return }
            do {
                sessions[node] = try await api.ps(node: node)
                psGen[node, default: 0] += 1
                sweepPending(node)
                if node == "local" {
                    asks[node] = (try? await api.asks(node: node)) ?? []
                    if let list = try? await api.topics() { topics = list }
                }
            } catch {
                lastError = "\(node): \(error.localizedDescription)"
            }
        }
    }

    // MARK: sessions

    /// A view is showing `ref`: keep its transcript current until every view showing it has called `closed`.
    public func opened(_ ref: SessionRef) {
        open[ref, default: 0] += 1
        Task { await loadTranscript(ref) }
    }

    public func closed(_ ref: SessionRef) {
        guard let n = open[ref] else { return }
        open[ref] = n > 1 ? n - 1 : nil
    }

    /// Reads the entries after the last one held. One read in flight per session; a change during it reads again after it,
    /// so a reply that lands while the message is being read is never left out.
    public func loadTranscript(_ ref: SessionRef) async {
        if reading[ref] != nil {
            reading[ref] = true
            return
        }
        reading[ref] = false
        defer { reading[ref] = nil }
        repeat {
            reading[ref] = false
            guard let api else { return }
            do {
                let page = try await api.transcript(ref, after: transcripts[ref]?.last?.n ?? 0, foldSubagents: true)
                if streaming[ref] != page.streaming { streaming[ref] = page.streaming }
                if let subs = page.subagents, !subs.isEmpty {
                    var merged = subagents[ref] ?? [:]
                    for (k, v) in subs { merged[k] = v }
                    subagents[ref] = merged
                }
                if !page.entries.isEmpty {
                    let have = transcripts[ref] ?? []
                    let last = have.last?.n ?? 0
                    let hasGap: Bool
                    if page.folded == true {
                        hasGap = page.gap == true
                    } else if last > 0, let first = page.entries.first?.n {
                        hasGap = first > last + 1
                    } else {
                        hasGap = false
                    }
                    if hasGap {
                        // More landed than one page holds (the node keeps the newest): start again from this page,
                        // since paging back reads only before the first entry held and would never fill the hole.
                        transcripts[ref] = page.entries
                    } else {
                        transcripts[ref] = have + page.entries.filter { $0.n > last }
                    }
                    settlePending(ref, with: page.entries)
                }
                settling.remove(ref)
            } catch {
                if error is WireError { settling.remove(ref) }
                lastError = "\(ref): \(error.localizedDescription)"
            }
        } while reading[ref] == true
    }

    /// The bytes of a stored image, from memory when held (images never change). Throws `DetailError`.
    public func image(_ ref: SessionRef, id: String) async throws -> ImageData {
        let key = DetailKey(ref: ref, id: id)
        if let hit = imageCache.get(key) { return hit }
        guard let api else { throw DetailError.notConnected }
        let img = try await api.image(ref, id: id)
        imageCache.put(key, img)
        return img
    }

    /// One tool call in full. A finished call is held in memory; a pending one is read again each time.
    /// Throws `DetailError`.
    public func toolCall(session ref: SessionRef, index: Int) async throws -> ToolCallDetails {
        let key = DetailKey(ref: ref, id: String(index))
        if let hit = callCache[key] { return hit }
        guard let api else { throw DetailError.notConnected }
        let d = try await api.toolCall(ref, index: index)
        if !d.pending {
            if callCache.count >= Self.callCacheLimit { callCache.removeAll() }
            callCache[key] = d
        }
        return d
    }

    /// Whether entries before the first one held exist (the view offers to read further back).
    public func hasOlder(_ ref: SessionRef) -> Bool {
        (transcripts[ref]?.first?.n ?? 0) > 1
    }

    /// Reads up to `limit` entries before the first one held and puts them in front, as scrolling up on the page does.
    /// Returns false when nothing was read.
    @discardableResult
    public func loadOlder(_ ref: SessionRef, limit: Int = 100) async -> Bool {
        guard let api, let first = transcripts[ref]?.first?.n, first > 1 else { return false }
        do {
            let page = try await api.transcript(ref, before: first, limit: limit, foldSubagents: true)
            if let subs = page.subagents, !subs.isEmpty {
                var merged = subagents[ref] ?? [:]
                for (k, v) in subs { merged[k] = v }
                subagents[ref] = merged
            }
            let held = transcripts[ref] ?? []
            let older = page.entries.filter { $0.n < (held.first?.n ?? Int.max) }
            guard !older.isEmpty else { return false }
            transcripts[ref] = older + held
            return true
        } catch {
            lastError = "\(ref): \(error.localizedDescription)"
            return false
        }
    }

    /// Reads the child entries inside a folded subagent call.
    public func subagentEntries(_ ref: SessionRef, parent callID: String, limit: Int = 200) async throws -> [TranscriptEntry] {
        guard let api else { throw DetailError.notConnected }
        do {
            return try await api.transcript(ref, limit: limit, parent: callID).entries
        } catch let e as WireError {
            throw e.code == "not_found" ? DetailError.notFound(e.message) : DetailError.page(e)
        }
    }

    /// The italic copy gives way when the transcript holds the message (matched on normalized text, and on image count
    /// when the entry lists its pictures; once each). The node trims the echoed body and may store line breaks
    /// differently, so the comparison ignores both.
    private func settlePending(_ ref: SessionRef, with entries: [TranscriptEntry]) {
        guard var list = pending[ref], !list.isEmpty else { return }
        for e in entries where e.kind == "user" {
            let entryText = Self.normalized(e.text ?? "")
            let entryImages = e.images?.count ?? 0
            if let i = list.firstIndex(where: {
                !$0.isFailed && e.n > $0.base && Self.normalized($0.text) == entryText
                    && ($0.images.isEmpty || entryImages == 0 || $0.images.count == entryImages)
            }) {
                list.remove(at: i)
            }
        }
        pending[ref] = list
    }

    /// A harness that rewrote the text leaves no match: once the session is idle with nothing unanswered, the transcript
    /// is the truth, and a send the node took before the last ps reading gives way.
    private func sweepPending(_ node: String) {
        let gen = psGen[node] ?? 0
        for (ref, list) in pending where ref.node == node {
            guard let r = row(ref), r.state == .idle, (r.pendingQuestions ?? 0) == 0 else { continue }
            let keep = list.filter { !($0.accepted && gen > $0.psGen) }
            if keep.count != list.count { pending[ref] = keep }
        }
    }

    static func normalized(_ s: String) -> String {
        s.replacingOccurrences(of: "\r\n", with: "\n").trimmingCharacters(in: .whitespacesAndNewlines)
    }

    public func setDraft(_ ref: SessionRef, _ text: String) {
        drafts[ref] = text.isEmpty ? nil : text
    }

    /// The draft to send, emptied from the store.
    public func takeDraft(_ ref: SessionRef) -> String {
        drafts.removeValue(forKey: ref) ?? ""
    }

    @discardableResult
    /// With `topic`, `ref` is that topic's lead and the send goes to `chief` in the topic, which wakes a hibernated lead.
    public func send(_ ref: SessionRef, text: String, images: [ImageAttachment] = [], topic: String? = nil) async -> Bool {
        var p = PendingSend(id: UUID(), text: text, images: images, status: .sending)
        p.base = transcripts[ref]?.last?.n ?? 0
        pending[ref, default: []].append(p)
        if !images.isEmpty {
            do {
                try ImageAttachment.validate(images)
            } catch {
                mark(ref, p.id, .failed(error.localizedDescription))
                return false
            }
        }
        guard let api else {
            mark(ref, p.id, .failed("not connected"))
            return false
        }
        do {
            let r: SendResult
            do {
                r = try await api.send(ref, text: text, images: images, topic: topic)
            } catch let e as WireError where topic == nil && (e.code == "session_exited" || e.code == "session_dead") {
                // An ended session is resumed once and sent to again; the PM of a done topic reopens the topic.
                if let id = leadHistory(ref), topics.first(where: { $0.id == id })?.status == "done" {
                    _ = try await api.reopenTopic(id: id)
                } else {
                    _ = try await api.resume(ref)
                }
                r = try await api.send(ref, text: text, images: images, topic: topic)
            }
            if let stored = r.images, stored.count == images.count {
                for (info, att) in zip(stored, images) {
                    imageCache.put(DetailKey(ref: ref, id: info.id), ImageData(info: info, data: att.data))
                }
            }
            if let i = pending[ref]?.firstIndex(where: { $0.id == p.id }) {
                pending[ref]?[i].accepted = true
                pending[ref]?[i].psGen = psGen[ref.node] ?? 0
            }
            if r.queued == true { mark(ref, p.id, .queued) }
            if row(ref)?.isTerminal == true { pending[ref]?.removeAll { $0.id == p.id } }
            return true
        } catch {
            // A refusal from the page is certain; anything else (a drop, a timeout) leaves the outcome unknown.
            let status: PendingSend.Status = error is WireError ? .failed(error.localizedDescription) : .interrupted
            mark(ref, p.id, status)
            if status == .interrupted { settling.insert(ref) }
            return false
        }
    }

    /// True once the store is live and the post-reconnect transcript read for `ref` has completed.
    public func canRetryInterrupted(_ ref: SessionRef) -> Bool {
        connection == .live && !settling.contains(ref)
    }

    public func discardPending(_ ref: SessionRef, _ id: UUID) {
        pending[ref]?.removeAll { $0.id == id }
        if pending[ref]?.contains(where: { $0.status == .interrupted }) != true {
            settling.remove(ref)
        }
    }

    private func mark(_ ref: SessionRef, _ id: UUID, _ s: PendingSend.Status) {
        guard let i = pending[ref]?.firstIndex(where: { $0.id == id }) else { return }
        pending[ref]?[i].status = s
    }

    // MARK: inbox actions

    public func answer(_ ref: SessionRef, question: Question, text: String) async -> Bool {
        await run("answer \(ref)") { try await $0.answer(ref, question: question.id, text: text) }
    }

    public func acceptRecommendation(_ ref: SessionRef, question: Question) async -> Bool {
        await answer(ref, question: question, text: OperatorAPI.recommendationText)
    }

    public func dismiss(_ ref: SessionRef, question: Question) async -> Bool {
        await run("dismiss \(ref)") { try await $0.dismiss(ref, question: question.id) }
    }

    /// Answers an ask with yes through the page relay. A release grant may be refused by the server (`login_needed`)
    /// and must then be confirmed on the page with a passkey.
    public func allow(_ ask: Ask, node: String) async -> Bool {
        let ok = await run("allow \(ask.id)") { try await $0.allow(ask: ask.id, node: node) }
        if ok { refresh(node: node) }
        return ok
    }

    public func deny(_ ask: Ask, node: String) async -> Bool {
        let ok = await run("deny \(ask.id)") { try await $0.deny(ask: ask.id, node: node) }
        if ok { refresh(node: node) }
        return ok
    }

    public func cancel(_ ref: SessionRef) async -> Bool {
        await run("cancel \(ref)") { try await $0.cancel(ref) }
    }

    public func stopSession(_ ref: SessionRef) async -> Bool {
        await run("stop \(ref)") { try await $0.stop(ref) }
    }

    // MARK: participants

    /// The session a topic names `<node>/<name>`: this node is `local` to the app, and each peer keeps its name.
    public func participantRef(_ session: String) -> SessionRef {
        guard let i = session.firstIndex(of: "/") else { return SessionRef(node: "local", name: session) }
        let node = String(session[..<i]), name = String(session[session.index(after: i)...])
        let peer = nodes.contains { $0.name == node && $0.kind != "local" }
        return SessionRef(node: peer ? node : "local", name: name)
    }

    /// A participant's badge: its agent, else its name. Once its row is gone, the agent is the one a topic recorded.
    public func participantLabel(_ session: String) -> String {
        let ref = participantRef(session)
        if let row = row(ref) { return row.agent.flatMap { $0.isEmpty ? nil : $0 } ?? ref.name }
        let gone = topics.lazy.flatMap { $0.participants ?? [] }.first { $0.agent != nil && self.participantRef($0.session) == ref }
        return gone?.agent ?? ref.name
    }

    /// The sending session of a log row; nil for the owner.
    func sender(_ line: TopicLogLine) -> SessionRef? {
        guard let from = line.from, from != "operator" else { return nil }
        return participantRef(line.fromSession ?? from)
    }

    /// The sender of a message in a topic's window: `from` and `role` as a transcript entry holds them, or a log row's session.
    /// An external device names itself, so its name never reads as the owner or a session; a bare `op` or `terminal` is the
    /// node's own mark, while `<node>/op` is a session of that name.
    func threadSender(from: String, role: String? = nil, topic: String) -> ThreadSender {
        if role == "external" { return ThreadSender(.agent, from) }
        let ref = participantRef(from)
        if ref.name == "operator" { return .owner }
        if role == "monitor" || from == "op" { return ThreadSender(.notice, "Notice") }
        if role == "unverified" || from == "terminal" { return ThreadSender(.terminal, "Terminal") }
        let row = row(ref), lead = topics.first { $0.id == topic }.flatMap(leadRef)
        if role == "chief" || ref == lead || row?.leadOf?.isEmpty == false || row?.role == "chief" { return .chief }
        return ThreadSender(.agent, participantLabel(from), fallback: ref.name)
    }

    /// Who wrote a transcript entry of a topic lead: the lead itself, or whoever sent it the message.
    public func threadSender(_ entry: TranscriptEntry, topic: String) -> ThreadSender {
        entry.kind == "assistant" ? .chief : threadSender(from: entry.from ?? "", role: entry.role, topic: topic)
    }

    /// Who wrote a row of a topic's log; a row that names nobody is the owner's.
    public func threadSender(_ line: TopicLogLine, topic: String) -> ThreadSender {
        guard let from = line.from, participantRef(from).name != "operator" else { return .owner }
        var session = line.fromSession ?? from
        // A lead's reply holds its bare name in `from_session`; the node comes from `from`.
        if !session.contains("/"), let i = from.firstIndex(of: "/") { session = from[...i] + session }
        return threadSender(from: session, topic: topic)
    }

    /// Who wrote a post's own text; nil until its log row is loaded.
    public func postSender(_ id: String) -> ThreadSender? {
        topicLogs[id]?.first { $0.id == "post/\(id)" }.map { threadSender($0, topic: id) }
    }

    /// The rows of a topic's log its lead never saw: worker replies and owner-worker messages, not the post.
    public func participantRows(topic: String) -> [TopicLogLine] {
        guard let lead = topics.first(where: { $0.id == topic })?.lead else { return [] }
        let names = { (v: String?) in v.map { $0 == lead || $0.hasSuffix("/" + lead) } ?? false }
        return (topicLogs[topic] ?? []).filter {
            $0.kind == "message" && $0.id != "post/\(topic)" && !names($0.from) && !names($0.fromSession) && !names($0.toSession)
        }
    }

    /// The worker text from a lead's thread goes to: its first word is `@<name or agent>` of a participant other than the lead.
    public func route(_ text: String, topic: String) -> SessionRef? {
        guard text.hasPrefix("@"), let t = topics.first(where: { $0.id == topic }) else { return nil }
        let word = text.dropFirst().prefix { !$0.isWhitespace }.lowercased()
        guard !word.isEmpty else { return nil }
        let hit = (t.participants ?? []).first { p in
            let ref = participantRef(p.session)
            return ref.name != t.lead && (ref.name.lowercased() == word || row(ref)?.agent?.lowercased() == word)
        }
        return hit.map { participantRef($0.session) }
    }

    /// A topic's summary, or nil on any error (an older node has none), which leaves `lastError` alone.
    public func topicSummary(_ id: String, redo: Bool = false) async -> TopicSummary? {
        guard let api else { return nil }
        return try? await api.topicSummary(id: id, redo: redo)
    }

    /// The log row a summary line was made from; nil until it is loaded.
    public func summaryRow(_ line: SummaryLine, topic: String) -> TopicLogLine? {
        topicLogs[topic]?.first { $0.n == line.n }
    }

    /// Sends the owner's text to a worker, resuming it once when it has ended.
    public func sendToWorker(_ ref: SessionRef, text: String, images: [ImageAttachment] = []) async -> Bool {
        await run("send \(ref)") { api in
            do {
                _ = try await api.send(ref, text: text, images: images)
            } catch let e as WireError where e.code == "session_exited" {
                _ = try await api.resume(ref)
                _ = try await api.send(ref, text: text, images: images)
            }
        }
    }

    /// The transcript entries of a worker reply's turn, read on the worker's node.
    public func turnEntries(_ line: TopicLogLine) async -> [TranscriptEntry] {
        guard let span = line.entries, let ref = sender(line), let api else { return [] }
        do {
            return try await api.transcript(ref, before: span.last + 1, limit: min(span.last - span.first + 1, 1000)).entries
        } catch {
            lastError = "transcript \(ref): \(error.localizedDescription)"
            return []
        }
    }
    // MARK: start and resume

    public func projects(node: String = "local") async -> [ProjectInfo] {
        guard let api else { return [] }
        do {
            return try await api.projects(node: node)
        } catch {
            lastError = "projects on \(node): \(error.localizedDescription)"
            return []
        }
    }

    /// Starts a session in a project; the new session's ref, or nil (see `lastError`).
    public func startSession(project: String, node: String = "local") async -> SessionRef? {
        await started(node, "start \(project)") { try await $0.start(project: project, node: node) }
    }

    public func startSession(dir: String, tool: String, config: String? = nil, node: String = "local") async -> SessionRef? {
        await started(node, "start \(tool)") { try await $0.start(dir: dir, tool: tool, config: config, node: node) }
    }

    public func resume(_ ref: SessionRef) async -> Bool {
        await started(ref.node, "resume \(ref)") { try await $0.resume(ref) } != nil
    }

    // MARK: topics

    public func createTopic(title: String, workflow: String? = nil, issue: Int? = nil, brief: String? = nil,
                            quote: PostQuote? = nil) async -> TopicRecord? {
        guard let api else {
            lastError = "new topic: not connected"
            return nil
        }
        do {
            let rec = try await api.createTopic(title: title, workflow: workflow, issue: issue, brief: brief, quote: quote)
            refresh(node: "local")
            return rec
        } catch {
            lastError = "new topic: \(error.localizedDescription)"
            return nil
        }
    }

    @discardableResult
    public func closeTopic(id: String) async -> Bool {
        guard let api else {
            lastError = "close topic \(id): not connected"
            return false
        }
        do {
            _ = try await api.closeTopic(id: id)
            refresh(node: "local")
            return true
        } catch {
            lastError = "close topic \(id): \(error.localizedDescription)"
            return false
        }
    }

    @discardableResult
    public func reopenTopic(id: String) async -> Bool {
        guard await run("reopen topic \(id)", { _ = try await $0.reopenTopic(id: id) }) else { return false }
        refresh(node: "local")
        return true
    }

    // MARK: posts

    /// How long a done topic stays in Activity and has its log read after it closed.
    public static let postKeep: TimeInterval = 7 * 86400

    /// The topics Activity and the log reader cover: open, or done within `postKeep`; the newest `bumpedAt ?? createdAt` first.
    public func posts(now: Date = .now) -> [TopicRecord] {
        let cut = now.addingTimeInterval(-Self.postKeep)
        return topics.filter { $0.status == "open" || (WireTime.parse($0.closedAt) ?? .distantPast) >= cut }
            .sorted { a, b in
                let x = Self.postedAt(a), y = Self.postedAt(b)
                return x != y ? x > y : a.id < b.id
            }
    }

    /// When a post last moved up Pulse: its bump, else its creation.
    public static func postedAt(_ t: TopicRecord) -> Date {
        WireTime.parse(t.bumpedAt ?? t.createdAt) ?? .distantPast
    }

    /// Topic id -> the `bumpedAt ?? createdAt` this device last read it at; kept in `defaults`, never on the node.
    public private(set) var postRead: [String: String] = [:]
    static let postReadKey = "pulse.read"

    /// An open post is unread until read on this device, and again once bumped past the stamp it was read at; a done
    /// post never is, so the bump of `topic.done` does not mark it.
    public func isUnread(_ t: TopicRecord) -> Bool {
        t.status != "done" && Self.postedAt(t) > (WireTime.parse(postRead[t.id]) ?? .distantPast)
    }

    public func markRead(_ id: String) {
        guard let t = topics.first(where: { $0.id == id }), let at = t.bumpedAt ?? t.createdAt else { return }
        postRead[id] = at
        defaults.set(postRead, forKey: Self.postReadKey)
    }

    /// The topics Pulse lists under `filter`, every topic of the node, done ones with no time limit; ordered as `posts()`.
    public func pulse(_ filter: PulseFilter) -> [TopicRecord] {
        topics.filter { t in
            switch filter {
            case .active: t.status != "done"
            case .unread: isUnread(t)
            case .done: t.status == "done"
            case .all: true
            }
        }
        .sorted { a, b in
            let x = Self.postedAt(a), y = Self.postedAt(b)
            return x != y ? x > y : a.id < b.id
        }
    }

    /// The lead of a topic, once the node has started one.
    public func leadRef(_ t: TopicRecord) -> SessionRef? {
        guard let lead = t.lead, !lead.isEmpty else { return nil }
        return SessionRef(node: "local", name: lead)
    }

    /// The topic `ref` leads, unless that topic is done: a send to it goes through `chief` and the topic.
    public func leadTopic(_ ref: SessionRef) -> String? {
        guard ref.node == "local", let id = row(ref)?.leadOf, !id.isEmpty else { return nil }
        return topics.first { $0.id == id }?.status == "done" ? nil : id
    }

    /// The topic `ref` leads, done or not: the post whose participant rows its Thread shows.
    public func leadHistory(_ ref: SessionRef) -> String? {
        guard ref.node == "local", let id = row(ref)?.leadOf, !id.isEmpty else { return nil }
        return id
    }

    /// The `IssueLinks` context of a session's Thread: the chief's own for the root chief, else its project, else its topic's.
    public func issueContext(_ ref: SessionRef) -> String? {
        guard let row = row(ref) else { return ref == SessionRef(node: "local", name: "chief") ? nil : "" }
        if row.role == "chief" && (row.leadOf ?? "").isEmpty { return nil }
        if let project = row.project, !project.isEmpty { return project }
        let topic = [row.topic, row.leadOf].compactMap { $0 }.first { !$0.isEmpty }
        return topic.flatMap { issueContext(topic: $0) }
    }

    /// The `IssueLinks` context of a topic: its project, the chief's own without one, none while the topic is not loaded.
    public func issueContext(topic id: String) -> String? {
        guard let topic = topics.first(where: { $0.id == id }) else { return "" }
        return topic.project.flatMap { $0.isEmpty ? nil : $0 }
    }

    /// Changes when post `t` may have new log rows: a bump, its lead's last message, or the state or last message of a
    /// session bound to it.
    public func postLogKey(_ t: TopicRecord) -> String {
        let lead = leadRef(t).flatMap { row($0)?.lastMessageAt } ?? ""
        let bound = sessions.values.joined().filter { $0.topic == t.id }.map { "\($0.name):\($0.stateRaw)@\($0.lastMessageAt ?? "")" }
        return ([t.id, t.bumpedAt ?? "", lead] + bound.sorted()).joined(separator: "=")
    }

    /// The text a `--post` topic was published with: its log row `post/<id>`.
    public func postText(_ id: String) -> String? {
        topicLogs[id]?.first { $0.id == "post/\(id)" }?.text
    }

    /// A card's preview: the post's newest message row, a participant's as `<label>: <first line>`; with no rows, the lead's
    /// last line, else the post text.
    public func postPreview(_ t: TopicRecord) -> String {
        guard let l = topicLogs[t.id]?.last(where: { $0.kind == "message" }) else {
            if let ref = leadRef(t), let line = row(ref)?.lastLine, !line.isEmpty { return line }
            return postText(t.id) ?? ""
        }
        let first = (l.text ?? "").split(separator: "\n").map { $0.trimmingCharacters(in: .whitespaces) }.first { !$0.isEmpty } ?? ""
        guard l.id != "post/\(t.id)", let from = sender(l), from != leadRef(t) else { return first }
        return participantLabel(l.fromSession ?? l.from ?? "") + ": " + first
    }

    /// The message lines of every post's log, newest first, at most 200.
    public func activity(now: Date = .now) -> [PostActivity] {
        let rows = posts(now: now).flatMap { t in (topicLogs[t.id] ?? []).map { PostActivity(topic: t, line: $0) } }
        return Array(rows.sorted { a, b in a.at != b.at ? a.at > b.at : a.line.n > b.line.n }.prefix(200))
    }

    /// A post's title: the first non-empty line of its text, cut to 80 characters (Unicode scalars, as the page cuts runes).
    public static func postTitle(_ text: String) -> String {
        let line = text.split(separator: "\n").map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.first { !$0.isEmpty } ?? ""
        return String(String.UnicodeScalarView(line.unicodeScalars.prefix(80)))
    }

    /// A new post: `topic.new` with the title from `text`, the whole text as the brief, a lead, and `quote` when given.
    /// With `images`, the lead starts idle and the text and images follow as a `send` to it; with a quote the text stays
    /// the brief and the send carries the images alone. An image-only post is titled after its first image.
    public func createPost(text: String, images: [ImageAttachment] = [], quote: PostQuote? = nil) async -> TopicRecord? {
        let body = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !images.isEmpty else {
            guard !body.isEmpty else { return nil }
            let rec = await createTopic(title: Self.postTitle(body), brief: body, quote: quote)
            if let rec, let lead = leadRef(rec) { taken(lead, text: body, images: []) }
            return rec
        }
        do {
            try ImageAttachment.validate(images)
        } catch {
            lastError = "new post: \(error.localizedDescription)"
            return nil
        }
        let named = images.first { !$0.name.isEmpty }?.name ?? "Image"
        let title = body.isEmpty ? named : Self.postTitle(body)
        guard let rec = await createTopic(title: title, brief: quote == nil ? nil : (body.isEmpty ? title : body), quote: quote),
              let api else { return nil }
        do {
            let r = try await api.send(SessionRef(node: "local", name: "chief"), text: quote == nil ? body : "", images: images,
                                       topic: rec.id)
            cacheSent(r, images: images)
            refresh(node: "local")
            if let lead = leadRef(rec) { taken(lead, text: body, images: images) }
            return rec
        } catch {
            lastError = "post \(rec.id) was created, but its images were not sent: \(error.localizedDescription)"
            return nil
        }
    }

    /// The italic copy of a send the node already took for `ref`, made by a call other than `send`.
    private func taken(_ ref: SessionRef, text: String, images: [ImageAttachment]) {
        var p = PendingSend(id: UUID(), text: text, images: images, status: .sending)
        p.base = transcripts[ref]?.last?.n ?? 0
        p.accepted = true
        p.psGen = psGen[ref.node] ?? 0
        pending[ref, default: []].append(p)
    }

    /// Holds the bytes of images a send stored, under the session that took them.
    private func cacheSent(_ r: SendResult, images: [ImageAttachment]) {
        guard let stored = r.images, stored.count == images.count else { return }
        let ref = SessionRef(node: "local", name: r.name)
        for (info, att) in zip(stored, images) {
            imageCache.put(DetailKey(ref: ref, id: info.id), ImageData(info: info, data: att.data))
        }
    }

    /// The paragraphs of a message: maximal runs of non-blank lines, each kept verbatim.
    /// A `<details>` block with a later `</details>`, and a fenced code block, stay one paragraph across blank lines.
    public static func paragraphs(_ text: String) -> [String] {
        var out: [String] = []
        var run: [Substring] = []
        var inside = false
        var fence = CodeFence()
        for line in text.split(separator: "\n", omittingEmptySubsequences: false) {
            let fenced = fence.take(line)
            if !inside && !fenced && line.trimmingCharacters(in: .whitespaces).isEmpty {
                if !run.isEmpty { out.append(run.joined(separator: "\n")) }
                run = []
            } else {
                run.append(line)
            }
            if fenced || MarkdownBlock.quoted(line) != nil { continue }
            let open = line.range(of: "<details", options: [.caseInsensitive, .backwards])
            let close = line.range(of: "</details>", options: [.caseInsensitive, .backwards])
            if let o = open, close.map({ $0.lowerBound < o.lowerBound }) ?? true {
                inside = MarkdownBlock.find("</details>", in: text[o.upperBound...]) != nil
            } else if close != nil {
                inside = false
            }
        }
        if !run.isEmpty { out.append(run.joined(separator: "\n")) }
        return out
    }

    /// A quote of `text` from post `post`: the newest loaded `message` row that holds it byte for byte, with the text cut
    /// to 4096 bytes on a character boundary. Nil when no loaded row holds it.
    public func quote(post: String, text: String) -> PostQuote? {
        let holds = (topicLogs[post] ?? []).filter { $0.kind == "message" && ($0.text ?? "").range(of: text, options: .literal) != nil }
        guard !text.isEmpty, let row = holds.max(by: { $0.n < $1.n }) else { return nil }
        var cut = ""
        var bytes = 0
        for ch in text {
            let b = String(ch).utf8.count
            if bytes + b > 4096 { break }
            cut.append(ch)
            bytes += b
        }
        return PostQuote(post: post, n: row.n, text: cut)
    }

    /// Replies to a post that has no lead yet: the node starts its lead with the post, then delivers `text`.
    /// The lead's ref, or nil (see `lastError`).
    public func replyToPost(_ id: String, text: String, images: [ImageAttachment] = []) async -> SessionRef? {
        guard let api else {
            lastError = "reply to \(id): not connected"
            return nil
        }
        do {
            let r = try await api.send(SessionRef(node: "local", name: "chief"), text: text, images: images, topic: id)
            cacheSent(r, images: images)
            refresh(node: "local")
            let lead = SessionRef(node: "local", name: r.name)
            taken(lead, text: text, images: images)
            return lead
        } catch {
            lastError = "reply to \(id): \(error.localizedDescription)"
            return nil
        }
    }

    /// Reads the new lines of the log of each post, and of an older topic while its lead's Thread is open, and keeps the `message` ones. One read at a time; a call during it reads again after it.
    public func loadTopicLogs() async {
        if readingLogs != nil {
            readingLogs = true
            return
        }
        defer { readingLogs = nil }
        repeat {
            readingLogs = false
            guard let api else { return }
            let recent = posts()
            for t in recent + topics.filter({ t in open.keys.contains { leadHistory($0) == t.id } && !recent.contains { $0.id == t.id } }) {
                var after = logLast[t.id] ?? 0
                do {
                    while true {
                        let r = try await api.topicLog(id: t.id, after: after)
                        let msgs = r.lines.filter { $0.kind == "message" }
                        if !msgs.isEmpty { topicLogs[t.id, default: []] += msgs }
                        after = max(after, r.last)
                        if r.lines.isEmpty || (r.lines.count < 1000 && r.more != true) { break }
                    }
                } catch {
                    lastError = "topic log \(t.id): \(error.localizedDescription)"
                }
                logLast[t.id] = after
            }
        } while readingLogs == true
    }

    public func goals() async -> [Goal]? {
        guard let api else {
            lastError = "goals: not connected"
            return nil
        }
        do {
            return try await api.goals()
        } catch {
            lastError = "goals: \(error.localizedDescription)"
            return nil
        }
    }

    public func refusals(node: String = "local") async -> [Refusal]? {
        guard let api else {
            lastError = "refusals on \(node): not connected"
            return nil
        }
        do {
            return try await api.refusals(node: node)
        } catch {
            lastError = "refusals on \(node): \(error.localizedDescription)"
            return nil
        }
    }

    // MARK: session actions

    /// The rows the message box offers for `ref`, read once per session; a failed read is tried again next time.
    public func slashCommands(_ ref: SessionRef) async -> [SlashCommand] {
        if let have = slashHints[ref] { return have }
        guard let api, let list = try? await api.slashCommands(ref) else { return [] }
        slashHints[ref] = list.hints
        return list.hints
    }

    /// Ends the session and moves it to the node's trash (the page's Delete).
    @discardableResult
    public func kill(_ ref: SessionRef) async -> Bool {
        guard await run("delete \(ref)", { try await $0.kill(ref) }) else { return false }
        removed(ref)
        return true
    }

    /// Moves an ended terminal session to the node's trash.
    @discardableResult
    public func clear(_ ref: SessionRef) async -> Bool {
        guard await run("clear \(ref)", { try await $0.clear(ref) }) else { return false }
        removed(ref)
        return true
    }

    @discardableResult
    public func rename(_ ref: SessionRef, title: String) async -> Bool {
        let t = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard await run("rename \(ref)", { try await $0.rename(ref, title: t) }) else { return false }
        refresh(node: ref.node)
        return true
    }

    /// A fresh link for a mockup pane; the follow stream carries it to every viewer.
    public func renewMockup(_ pane: MockupPane) async -> Bool {
        await run("renew mockup \(pane.title)") { _ = try await $0.renewMockup(pane: pane.id) }
    }

    private func removed(_ ref: SessionRef) {
        sessions[ref.node]?.removeAll { $0.name == ref.name }
        transcripts[ref] = nil
        slashHints[ref] = nil
        refresh(node: ref.node)
    }

    private func started(_ node: String, _ what: String, _ f: (OperatorAPI) async throws -> StartResult) async -> SessionRef? {
        guard let api else {
            lastError = "\(what): not connected"
            return nil
        }
        do {
            let r = try await f(api)
            refresh(node: node)
            return SessionRef(node: node, name: r.name)
        } catch {
            lastError = "\(what): \(error.localizedDescription)"
            return nil
        }
    }

    public func terminal(_ ref: SessionRef) async -> TerminalChannel? {
        guard let api else { return nil }
        return row(ref)?.isTerminal == true ? await api.terminal(ref) : await api.attach(ref)
    }

    private func run(_ what: String, _ f: (OperatorAPI) async throws -> Void) async -> Bool {
        guard let api else {
            lastError = "\(what): not connected"
            return false
        }
        do {
            try await f(api)
            return true
        } catch {
            lastError = "\(what): \(error.localizedDescription)"
            return false
        }
    }
}

struct DetailKey: Hashable, Sendable {
    var ref: SessionRef
    var id: String
}

/// Images by last use, dropping the oldest once the bytes held pass `limit`.
struct ImageCache {
    let limit: Int
    private var items: [DetailKey: ImageData] = [:]
    private var order: [DetailKey] = []
    private(set) var bytes = 0

    init(limit: Int) { self.limit = limit }

    var count: Int { items.count }

    mutating func get(_ k: DetailKey) -> ImageData? {
        guard let v = items[k] else { return nil }
        order.removeAll { $0 == k }
        order.append(k)
        return v
    }

    mutating func put(_ k: DetailKey, _ v: ImageData) {
        guard v.data.count <= limit else { return }
        if let old = items[k] { bytes -= old.data.count; order.removeAll { $0 == k } }
        items[k] = v
        order.append(k)
        bytes += v.data.count
        while bytes > limit, let oldest = order.first {
            order.removeFirst()
            if let gone = items.removeValue(forKey: oldest) { bytes -= gone.data.count }
        }
    }
}

/// Who a message in a topic's window is from, as its avatar and header show it.
public struct ThreadSender: Sendable, Equatable {
    public enum Kind: Sendable { case owner, notice, terminal, chief, agent, unknown }

    public let kind: Kind
    public let label: String
    /// The first letter or digit of the sender's name, uppercased; `?` when it has none.
    public let initial: String

    public static let owner = ThreadSender(kind: .owner, label: "you", initial: letter("operator") ?? "?")
    public static let chief = ThreadSender(.chief, "Chief")

    /// `fallback` gives the initial when `label` has no letter or digit.
    init(_ kind: Kind, _ label: String, fallback: String = "") {
        let initial = Self.letter(label) ?? Self.letter(fallback)
        self.init(kind: initial == nil ? .unknown : kind, label: initial == nil ? "Unknown" : label, initial: initial ?? "?")
    }

    private init(kind: Kind, label: String, initial: String) {
        (self.kind, self.label, self.initial) = (kind, label, initial)
    }

    private static func letter(_ name: String) -> String? {
        name.first { $0.isLetter || $0.isNumber }.map { String($0.uppercased().prefix(1)) }
    }
}

/// One message of a post's log, for Activity.
public struct PostActivity: Sendable, Equatable, Identifiable {
    public let topic: TopicRecord
    public let line: TopicLogLine
    public var id: String { "\(topic.id)/\(line.n)" }
    public var at: Date { WireTime.parse(line.time) ?? .distantPast }

    /// `you` for the owner, `Chief` for the post's lead, else the sender as the log names it.
    public var author: String {
        guard let from = line.from, from != "operator" else { return "you" }
        if let lead = topic.lead, !lead.isEmpty, line.fromSession == lead || from.hasSuffix("/\(lead)") { return "Chief" }
        return from
    }
}

/// A run of message text, or one block of it that is drawn on its own.
public enum MarkdownBlock: Equatable, Sendable {
    public enum Align: Sendable { case leading, center, trailing }

    case text(String)
    case details(summary: String, open: Bool, body: String)
    case heading(level: Int, text: String)
    /// `marker` is `•`, or the item's own number with a dot; `depth` is 0 to 4.
    case item(depth: Int, marker: String, text: String)
    case code(String)
    /// The first row is the header. A row keeps the cells it has, so its count can differ from `align`'s.
    case table(align: [Align], rows: [[String]])
    /// The lines with one `>` taken off each.
    case quote(String)
    case rule

    /// `text` split at its `<details>…</details>` blocks, each ending at the first `</details>` after it. A
    /// block's leading `<summary>` is its summary, else "Details"; `open` among its attributes opens it. An opening tag
    /// with no close stays text, and a tag in a code fence or a quote belongs to that. What lies between is read line
    /// by line; runs of text are trimmed of newlines, and blank ones are left out.
    public static func parse(_ text: String) -> [MarkdownBlock] {
        var out: [MarkdownBlock] = []
        var rest = text[...]
        while let start = find("<details", in: rest),
              let gt = rest[start.upperBound...].firstIndex(of: ">"),
              let end = find("</details>", in: rest[rest.index(after: gt)...]) {
            out += lines(rest[..<start.lowerBound])
            var inner = rest[rest.index(after: gt)..<end.lowerBound]
            var summary = "Details"
            let lead = inner.drop { $0.isWhitespace }
            if lead.prefix(9).lowercased() == "<summary>", let close = lead.range(of: "</summary>", options: .caseInsensitive) {
                summary = lead[lead.index(lead.startIndex, offsetBy: 9)..<close.lowerBound].trimmingCharacters(in: .whitespacesAndNewlines)
                inner = lead[close.upperBound...]
            }
            let open = rest[start.upperBound..<gt].lowercased().split(whereSeparator: \.isWhitespace).contains { $0 == "open" || $0.hasPrefix("open=") }
            out.append(.details(summary: summary, open: open, body: inner.trimmingCharacters(in: .newlines)))
            rest = rest[end.upperBound...]
        }
        return out + lines(rest)
    }

    /// The first `tag` in `text` outside code fences and quotes.
    static func find(_ tag: String, in text: Substring) -> Range<String.Index>? {
        var fence = CodeFence()
        for line in text.split(whereSeparator: \.isNewline) where !fence.take(line) && quoted(line) == nil {
            if let found = line.range(of: tag, options: .caseInsensitive) { return found }
        }
        return nil
    }

    /// The blocks of text that holds no `<details>` block.
    private static func lines(_ text: Substring) -> [MarkdownBlock] {
        let lines = text.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline)
        var out: [MarkdownBlock] = [], run: [Substring] = [], code: [Substring] = []
        var fence = CodeFence(), i = 0
        func add(_ b: MarkdownBlock?) {
            if !run.allSatisfy({ $0.allSatisfy(\.isWhitespace) }) {
                out.append(.text(run.joined(separator: "\n").trimmingCharacters(in: .newlines)))
            }
            run = []
            if let b { out.append(b) }
        }
        /// Takes the lines from `i` on that carry on the block above them.
        func following(while more: (Int) -> Bool) -> [Substring] {
            let start = i
            while i < lines.count, more(i) { i += 1 }
            return Array(lines[start..<i])
        }
        func plain(_ n: Int) -> Bool {
            var opens = CodeFence()
            return !lines[n].allSatisfy(\.isWhitespace) && !opens.take(lines[n]) && single(lines[n]) == nil && quoted(lines[n]) == nil && columns(n) == nil
        }
        func columns(_ n: Int) -> [Align]? {
            guard n + 1 < lines.count, lines[n].range(of: #"(?<!\\)\|"#, options: .regularExpression) != nil,
                  let align = separator(lines[n + 1]), cells(lines[n]).count == align.count else { return nil }
            if case .heading? = single(lines[n]) { return nil }
            return align
        }
        while i < lines.count {
            let line = lines[i], inside = fence.isOpen
            i += 1
            if fence.take(line) {
                if !inside { code = [] } else if fence.isOpen { code.append(line) }
                if !fence.isOpen || i == lines.count { add(.code(code.joined(separator: "\n"))) }
            } else if let align = columns(i - 1) {
                i += 1
                add(.table(align: align, rows: [cells(line)] + following(while: plain).map(cells)))
            } else if case .item(let depth, let marker, let text)? = single(line) {
                let more = following(while: plain).map { $0.trimmingCharacters(in: .whitespaces) }
                add(.item(depth: depth, marker: marker, text: ([text] + more).joined(separator: "\n")))
            } else if let block = single(line) {
                add(block)
            } else if let first = quoted(line) {
                add(.quote(([first] + following { quoted(lines[$0]) != nil }.compactMap(quoted)).joined(separator: "\n")))
            } else {
                run.append(line)
            }
        }
        add(nil)
        return out
    }

    /// The heading, rule or list item that `line` is.
    private static func single(_ line: Substring) -> MarkdownBlock? {
        let body = line.drop { $0.isWhitespace }, marks = body.filter { !$0.isWhitespace }
        if marks.count >= 3, let c = marks.first, "-*_".contains(c), marks.allSatisfy({ $0 == c }) { return .rule }
        guard let space = body.firstIndex(where: \.isWhitespace) else { return nil }
        let mark = body[..<space], text = body[space...].trimmingCharacters(in: .whitespaces)
        if mark.count <= 6, mark.allSatisfy({ $0 == "#" }) { return .heading(level: mark.count, text: text) }
        let number = mark.dropLast()
        let numbered = (1...9).contains(number.count) && number.allSatisfy { ("0"..."9").contains($0) } && ".)".contains(mark.last!)
        guard numbered || ["-", "*", "+"].contains(mark) else { return nil }
        let indent = line.prefix { $0.isWhitespace }.reduce(0) { $0 + ($1 == "\t" ? 4 : 1) }
        return .item(depth: min(indent / 2, 4), marker: numbered ? "\(number)." : "•", text: text)
    }

    static func quoted(_ line: Substring) -> Substring? {
        let body = line.drop { $0.isWhitespace }
        guard body.first == ">" else { return nil }
        let text = body.dropFirst()
        return text.first == " " ? text.dropFirst() : text
    }

    /// A table row's cells; the outer pipes are optional and `\|` is a pipe in a cell.
    private static func cells(_ line: Substring) -> [String] {
        var out = [""]
        for c in line.trimmingCharacters(in: .whitespaces) {
            let last = out.count - 1, escaped = out[last].hasSuffix("\\")
            if c == "|", !escaped { out.append(""); continue }
            if c == "|" { out[last].removeLast() }
            out[last].append(c)
        }
        if out.count > 1, out[0].isEmpty { out.removeFirst() }
        if out.count > 1, out[out.count - 1].isEmpty { out.removeLast() }
        return out.map { $0.trimmingCharacters(in: .whitespaces) }
    }

    /// The column alignments when `line` is the row of dashes under a table's header.
    private static func separator(_ line: Substring) -> [Align]? {
        var out: [Align] = []
        for cell in cells(line) {
            let left = cell.hasPrefix(":"), right = cell.hasSuffix(":")
            let dashes = cell.dropFirst(left ? 1 : 0).dropLast(right ? 1 : 0)
            guard !dashes.isEmpty, dashes.allSatisfy({ $0 == "-" }) else { return nil }
            out.append(right ? (left ? .center : .trailing) : .leading)
        }
        return out
    }
}

/// The lists Pulse offers: open topics, unread open ones, done ones, or all.
public enum PulseFilter: String, CaseIterable, Sendable {
    case active, unread, done, all
}
