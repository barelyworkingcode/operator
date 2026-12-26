import Foundation

/// A node as the page's `nodes` method gives it.
public struct NodeInfo: Codable, Sendable, Equatable, Hashable, Identifiable {
    public var name: String
    public var kind: String
    public var os: String?
    public var online: Bool
    public var lastSeen: String?
    public var roles: [String]?
    public var parent: String?

    public var id: String { name }

    enum CodingKeys: String, CodingKey {
        case name, kind, os, online, roles, parent
        case lastSeen = "last_seen"
    }

    public init(name: String, kind: String = "node", os: String? = nil, online: Bool = true, lastSeen: String? = nil, roles: [String]? = nil, parent: String? = nil) {
        self.name = name
        self.kind = kind
        self.os = os
        self.online = online
        self.lastSeen = lastSeen
        self.roles = roles
        self.parent = parent
    }
}

public struct NodesResult: Codable, Sendable, Equatable {
    public var nodes: [NodeInfo]
}

/// docs/PROTOCOL.md, Session states. Unknown values keep their text.
public enum SessionState: Sendable, Equatable, Hashable {
    case starting, idle, busy, stalled, attached, running, needsYou, exited, dead
    case other(String)

    public init(_ raw: String) {
        switch raw {
        case "starting": self = .starting
        case "idle": self = .idle
        case "busy": self = .busy
        case "stalled": self = .stalled
        case "attached": self = .attached
        case "running": self = .running
        case "needs-you": self = .needsYou
        case "exited": self = .exited
        case "dead": self = .dead
        default: self = .other(raw)
        }
    }

    public var raw: String {
        switch self {
        case .starting: return "starting"
        case .idle: return "idle"
        case .busy: return "busy"
        case .stalled: return "stalled"
        case .attached: return "attached"
        case .running: return "running"
        case .needsYou: return "needs-you"
        case .exited: return "exited"
        case .dead: return "dead"
        case .other(let s): return s
        }
    }

    public var isLive: Bool { !(self == .exited || self == .dead) }

    /// The By-topic sort of the page: needs-you, stalled, busy, idle, the rest.
    public var rank: Int {
        switch self {
        case .needsYou: return 0
        case .stalled: return 1
        case .busy, .starting: return 2
        case .running, .attached: return 3
        case .idle: return 4
        case .other: return 5
        case .exited, .dead: return 6
        }
    }
}

public struct Question: Codable, Sendable, Equatable, Hashable, Identifiable {
    public var id: String
    public var question: String
    public var recommendation: String?
    public var askedAt: String?

    enum CodingKeys: String, CodingKey {
        case id, question, recommendation
        case askedAt = "asked_at"
    }

    public init(id: String, question: String, recommendation: String? = nil, askedAt: String? = nil) {
        self.id = id
        self.question = question
        self.recommendation = recommendation
        self.askedAt = askedAt
    }
}

/// The command that runs, or last ran, under a session outside its turn (ps `run`).
public struct RunInfo: Codable, Sendable, Equatable {
    public var command: String
    public var since: String
    public var endedAt: String?

    enum CodingKeys: String, CodingKey {
        case command, since
        case endedAt = "ended_at"
    }
}

/// What a session said it waits on (ps `waiting`); it stays on the row after `until` has passed.
public struct WaitInfo: Codable, Sendable, Equatable {
    public var until: String
    public var what: String
    public var since: String?
}

/// A `ps` row: the fields the app draws. The node sends more; unknown keys are ignored.
public struct SessionRow: Codable, Sendable, Equatable, Identifiable {
    public var name: String
    public var guid: String?
    public var tool: String?
    public var stateRaw: String
    public var reason: String?
    public var since: String?
    public var title: String?
    public var lastLine: String?
    public var dir: String?
    public var role: String?
    public var topic: String?
    public var leadOf: String?
    public var project: String?
    public var model: String?
    public var terminal: Bool?
    public var pendingQuestions: Int?
    public var questions: [Question]?
    public var latestQuestion: Question?
    public var viewers: Int?
    public var note: String?
    public var lastMessageAt: String?
    public var context: ContextFill?
    public var cache: CacheClock?
    /// A cold-restart chief only: when the node clears it for being cold (RFC 3339).
    public var coldDueAt: String?
    public var effort: String?
    public var turns: Int?
    /// The agent the session started with (`op start --agent`).
    public var agent: String?
    public var run: RunInfo?
    public var waiting: WaitInfo?

    public var id: String { guid ?? name }
    public var state: SessionState { SessionState(stateRaw) }
    /// A terminal tool (ps `terminal`): its pane is `terminal` and it has no chat.
    public var isTerminal: Bool { terminal == true }
    /// A chat tool in its terminal UI: the page opens it with `attach` (its Terminal view).
    public var inTerminalUI: Bool { !isTerminal && state == .attached }
    public var hasTerminal: Bool { isTerminal || inTerminalUI }
    public var displayTitle: String { (title?.isEmpty == false ? title : nil) ?? name }

    enum CodingKeys: String, CodingKey {
        case name, guid, tool, reason, since, title, dir, role, topic, project, model, terminal, questions, viewers, note
        case context, cache, effort, turns, agent, run, waiting
        case coldDueAt = "cold_due_at"
        case stateRaw = "state"
        case lastLine = "last_line"
        case leadOf = "lead_of"
        case pendingQuestions = "pending_questions"
        case latestQuestion = "latest_question"
        case lastMessageAt = "last_message_at"
    }

    public init(name: String, state: SessionState, tool: String? = nil, title: String? = nil, lastLine: String? = nil,
                terminal: Bool = false, questions: [Question] = [], role: String? = nil, topic: String? = nil,
                leadOf: String? = nil, since: String? = nil) {
        self.name = name
        self.guid = nil
        self.tool = tool
        self.stateRaw = state.raw
        self.title = title
        self.lastLine = lastLine
        self.terminal = terminal ? true : nil
        self.questions = questions.isEmpty ? nil : questions
        self.pendingQuestions = questions.count
        self.latestQuestion = questions.last
        self.role = role
        self.topic = topic
        self.leadOf = leadOf
        self.since = since
    }
}

public struct PSResult: Codable, Sendable, Equatable {
    public var sessions: [SessionRow]
}

/// A session as the app addresses it: the node that holds it and its name.
public struct SessionRef: Sendable, Hashable, Codable, CustomStringConvertible {
    public var node: String
    public var name: String

    public init(node: String, name: String) {
        self.node = node
        self.name = name
    }

    public var description: String { "\(node)/\(name)" }

    /// Parses a deep link path such as `local/claude-1` (the page's `#s=<node>/<session>`).
    public init?(path: String) {
        let parts = path.split(separator: "/", maxSplits: 1).map(String.init)
        guard parts.count == 2, !parts[0].isEmpty, !parts[1].isEmpty else { return nil }
        self.init(node: parts[0], name: parts[1])
    }
}

/// What a Mac window shows alone: a session, or a mockup or file preview (`mockup:<id>`, `file:<id>`).
/// A session is stored as a `SessionRef` is, so session windows saved by an older build still restore.
public enum PaneRef: Sendable, Hashable, Codable, CustomStringConvertible {
    case session(SessionRef)
    case preview(String)

    /// nil unless the id is `mockup:` or `file:` and then 1 to 64 ASCII letters, digits, `_` or `-`.
    public init?(preview id: String) {
        guard let colon = id.firstIndex(of: ":") else { return nil }
        let kind = id[..<colon], rest = id[id.index(after: colon)...]
        guard kind == "mockup" || kind == "file", (1...64).contains(rest.count),
              rest.allSatisfy({ $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "_" || $0 == "-") }) else { return nil }
        self = .preview(id)
    }

    public var description: String {
        switch self {
        case .session(let s): return s.description
        case .preview(let id): return id
        }
    }

    private enum Key: String, CodingKey { case preview }

    public init(from decoder: Decoder) throws {
        if let c = try? decoder.container(keyedBy: Key.self), let id = try c.decodeIfPresent(String.self, forKey: .preview) {
            self = .preview(id)
        } else {
            self = .session(try SessionRef(from: decoder))
        }
    }

    public func encode(to encoder: Encoder) throws {
        switch self {
        case .session(let s):
            try s.encode(to: encoder)
        case .preview(let id):
            var c = encoder.container(keyedBy: Key.self)
            try c.encode(id, forKey: .preview)
        }
    }
}

/// A verbatim passage of message row `n` of post `post`, sent with a new post (`topic.new` `quote`). The node sets `from`.
public struct PostQuote: Codable, Sendable, Equatable {
    public var post: String
    public var n: Int
    public var from: String?
    public var text: String

    public init(post: String, n: Int, from: String? = nil, text: String) {
        self.post = post
        self.n = n
        self.from = from
        self.text = text
    }
}

public struct TranscriptEntry: Codable, Sendable, Equatable, Identifiable {
    public var n: Int
    public var kind: String
    public var text: String?
    public var tool: String?
    public var from: String?
    public var role: String?
    public var re: String?
    /// The harness call id on a tool entry (wire key `"id"`).
    public var callID: String?
    /// The parent Task/Agent call id on an entry made inside a subagent.
    public var parent: String?
    /// Subagent type on a parent Agent/Task tool entry (e.g. `"Explore"`).
    public var subagent: String?
    /// The pictures sent with a user message; `MeshStore.image` reads the bytes.
    public var images: [ImageInfo]?
    /// The passage a new post quoted, on its first user entry; `quote.post` links back to the source post.
    public var quote: PostQuote?
    /// When the entry was written (RFC 3339).
    public var at: String?

    public var id: Int { n }

    enum CodingKeys: String, CodingKey {
        case n, kind, text, tool, from, role, re, parent, subagent, images, quote, at
        case callID = "id"
    }

    public init(n: Int, kind: String, text: String?, tool: String? = nil, from: String? = nil, role: String? = nil,
                images: [ImageInfo]? = nil, callID: String? = nil, parent: String? = nil, subagent: String? = nil,
                quote: PostQuote? = nil) {
        self.images = images
        self.quote = quote
        self.n = n
        self.kind = kind
        self.text = text
        self.tool = tool
        self.from = from
        self.role = role
        self.callID = callID
        self.parent = parent
        self.subagent = subagent
    }
}

/// Folded metadata for one subagent tool call (`transcript` with `fold_subagents: true`).
public struct SubagentSummary: Codable, Sendable, Equatable {
    public var type: String?
    public var calls: Int
    public var totalCalls: Int?
    public var entries: Int
    public var bytes: Int
    public var running: Bool?
    public var last: Int?
    public var lastTool: String?
    public var lastToolN: Int?

    enum CodingKeys: String, CodingKey {
        case type, calls, entries, bytes, running, last
        case totalCalls = "total_calls"
        case lastTool = "last_tool"
        case lastToolN = "last_tool_n"
    }

    public init(type: String? = nil, calls: Int = 0, totalCalls: Int? = nil, entries: Int = 0,
                bytes: Int = 0, running: Bool? = nil, last: Int? = nil, lastTool: String? = nil, lastToolN: Int? = nil) {
        self.type = type
        self.calls = calls
        self.totalCalls = totalCalls
        self.entries = entries
        self.bytes = bytes
        self.running = running
        self.last = last
        self.lastTool = lastTool
        self.lastToolN = lastToolN
    }
}

/// What the node stored of one image: no path, no bytes.
public struct ImageInfo: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var name: String
    public var type: String
    public var bytes: Int

    public init(id: String, name: String, type: String, bytes: Int) {
        self.id = id
        self.name = name
        self.type = type
        self.bytes = bytes
    }
}

/// One image selected by the owner to send with a message.
public struct ImageAttachment: Sendable, Equatable, Identifiable {
    public static let maxCount = 4
    public static let maxTotalBytes = 700 * 1024

    public enum ValidationError: Error, Sendable, Equatable, LocalizedError {
        case tooMany(count: Int, max: Int)
        case tooLarge(bytes: Int, max: Int)
        case unsupportedType(name: String)
        case emptyData(name: String)

        public var errorDescription: String? {
            switch self {
            case .tooMany(let count, let max):
                return "a message takes at most \(max) images; \(count) selected"
            case .tooLarge(let bytes, let max):
                return "images total \(bytes) bytes; the cap is \(max) bytes (700 KiB)"
            case .unsupportedType(let name):
                return "\(name): only PNG, JPEG, GIF, and WebP images are supported"
            case .emptyData(let name):
                return "\(name): image is empty"
            }
        }
    }

    public var id: UUID
    public var name: String
    public var data: Data

    public init(id: UUID = UUID(), name: String, data: Data) {
        self.id = id
        self.name = name
        self.data = data
    }

    /// Sniffs the MIME type from magic bytes, matching the node's allowlist (PNG, JPEG, GIF, WebP).
    public static func detectMIME(_ data: Data) -> String? {
        let bytes = [UInt8](data.prefix(12))
        if bytes.count >= 8,
           bytes[0] == 0x89, bytes[1] == 0x50, bytes[2] == 0x4E, bytes[3] == 0x47,
           bytes[4] == 0x0D, bytes[5] == 0x0A, bytes[6] == 0x1A, bytes[7] == 0x0A {
            return "image/png"
        }
        if bytes.count >= 3, bytes[0] == 0xFF, bytes[1] == 0xD8, bytes[2] == 0xFF {
            return "image/jpeg"
        }
        if bytes.count >= 6,
           bytes[0] == 0x47, bytes[1] == 0x49, bytes[2] == 0x46, bytes[3] == 0x38,
           (bytes[4] == 0x37 || bytes[4] == 0x39), bytes[5] == 0x61 {
            return "image/gif"
        }
        if bytes.count >= 12,
           bytes[0] == 0x52, bytes[1] == 0x49, bytes[2] == 0x46, bytes[3] == 0x46,
           bytes[8] == 0x57, bytes[9] == 0x45, bytes[10] == 0x42, bytes[11] == 0x50 {
            return "image/webp"
        }
        return nil
    }

    public static func validate(_ images: [ImageAttachment]) throws {
        if images.count > maxCount {
            throw ValidationError.tooMany(count: images.count, max: maxCount)
        }
        var total = 0
        for img in images {
            let label = img.name.isEmpty ? "image" : img.name
            if img.data.isEmpty {
                throw ValidationError.emptyData(name: label)
            }
            if detectMIME(img.data) == nil {
                throw ValidationError.unsupportedType(name: label)
            }
            total += img.data.count
        }
        if total > maxTotalBytes {
            throw ValidationError.tooLarge(bytes: total, max: maxTotalBytes)
        }
    }
}

/// One stored image with its bytes (the `image` method).
public struct ImageData: Sendable, Equatable {
    public var info: ImageInfo
    public var data: Data
}

/// One tool call in full (`transcript` with `call`).
public struct ToolCallDetails: Codable, Sendable, Equatable {
    public var input: String
    public var output: String
    public var failed: Bool
    public var pending: Bool

    public init(input: String, output: String, failed: Bool = false, pending: Bool = false) {
        self.input = input
        self.output = output
        self.failed = failed
        self.pending = pending
    }
}

/// Why `image` or `toolCall` gave nothing.
public enum DetailError: Error, Sendable, Equatable, LocalizedError {
    case notConnected
    /// No such image, or the entry is not a tool call (`not_found`).
    case notFound(String)
    /// The node answered without the data: an adapter that cannot read calls, an older node.
    case unavailable
    case badData
    case page(WireError)

    public var errorDescription: String? {
        switch self {
        case .notConnected: return "not connected"
        case .notFound(let m): return m
        case .unavailable: return "the node cannot show this"
        case .badData: return "the node sent data the app cannot read"
        case .page(let e): return e.errorDescription
        }
    }
}

public struct TranscriptPage: Codable, Sendable, Equatable {
    public var name: String
    public var state: String?
    public var entries: [TranscriptEntry]
    public var first: Int?
    public var last: Int?
    public var total: Int?
    public var folded: Bool?
    public var gap: Bool?
    public var hasEarlier: Bool?
    public var subagents: [String: SubagentSummary]?
    public var streaming: String?

    enum CodingKeys: String, CodingKey {
        case name, state, entries, first, last, total, folded, gap, subagents, streaming
        case hasEarlier = "has_earlier"
    }

    public init(name: String, state: String? = nil, entries: [TranscriptEntry], first: Int? = nil,
                last: Int? = nil, total: Int? = nil, folded: Bool? = nil, gap: Bool? = nil,
                hasEarlier: Bool? = nil, subagents: [String: SubagentSummary]? = nil, streaming: String? = nil) {
        self.name = name
        self.state = state
        self.entries = entries
        self.first = first
        self.last = last
        self.total = total
        self.folded = folded
        self.gap = gap
        self.hasEarlier = hasEarlier
        self.subagents = subagents
        self.streaming = streaming
    }
}

/// An owner ask (docs/PROTOCOL.md, asks and approve).
public struct Ask: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var session: String?
    public var method: String?
    public var command: String?
    public var effect: String?
    public var askedAt: String?
    public var expiresAt: String?
    public var topic: String?

    enum CodingKeys: String, CodingKey {
        case id, session, method, command, effect, topic
        case askedAt = "asked_at"
        case expiresAt = "expires_at"
    }

    public init(id: String, session: String?, command: String?, effect: String?, askedAt: String? = nil) {
        self.id = id
        self.session = session
        self.command = command
        self.effect = effect
        self.askedAt = askedAt
    }
}

public struct AsksResult: Codable, Sendable, Equatable {
    public var asks: [Ask]
}

public struct SendResult: Codable, Sendable, Equatable {
    public var name: String
    public var messageID: String?
    public var stateBefore: String?
    public var stateAfter: String?
    public var queued: Bool?
    public var images: [ImageInfo]?

    enum CodingKeys: String, CodingKey {
        case name, queued, images
        case messageID = "message_id"
        case stateBefore = "state_before"
        case stateAfter = "state_after"
    }
}

/// A frame of the `changes` stream.
public enum Change: Sendable, Equatable {
    case sync
    case status(session: String)
    case transcript(session: String)
    case other(String)

    init(_ v: JSONValue) {
        let kind = v["kind"]?.stringValue ?? ""
        let session = v["session"]?.stringValue ?? ""
        switch kind {
        case "sync": self = .sync
        case "status": self = .status(session: session)
        case "transcript": self = .transcript(session: session)
        default: self = .other(kind)
        }
    }
}

/// The end of a terminal stream.
public struct TerminalExit: Sendable, Equatable {
    public var state: String?
    public var reason: String?
    public var exitCode: Int?

    public var label: String {
        if state == "exited" {
            if reason == "tool_exit", let c = exitCode { return "Exited (code \(c))" }
            return reason.map { "Exited (\($0))" } ?? "Exited"
        }
        return "Detached"
    }
}

/// Times on the wire are RFC 3339, with or without fractional seconds.
public enum WireTime {
    /// The shared formatters are not thread-safe on Linux; every use holds this lock.
    private static let lock = NSLock()
    private nonisolated(unsafe) static var cache: [String: Date] = [:]
    private nonisolated(unsafe) static let fractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()
    private nonisolated(unsafe) static let plain: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()

    public static func parse(_ s: String?) -> Date? {
        guard let s else { return nil }
        lock.lock()
        defer { lock.unlock() }
        if let d = cache[s] { return d }
        let d = fractional.date(from: s) ?? plain.date(from: s)
        if let d {
            if cache.count >= 4096 { cache.removeAll(keepingCapacity: true) }
            cache[s] = d
        }
        return d
    }

    public static func format(_ d: Date) -> String {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f.string(from: d)
    }
}

/// A project as the page's `project.ls` gives it (the page drops secrets and the repo, and keeps where its issues are).
public struct ProjectInfo: Codable, Sendable, Equatable, Identifiable {
    public var name: String
    public var dir: String?
    public var tool: String?
    public var git: Bool?
    /// The address of an issue, `{number}` where its number goes.
    public var issueURL: String?
    public var node: String?

    public var id: String { name }

    enum CodingKeys: String, CodingKey {
        case name, dir, tool, git, node
        case issueURL = "issue_url"
    }

    public init(name: String, dir: String? = nil, tool: String? = nil, issueURL: String? = nil) {
        self.name = name
        self.dir = dir
        self.tool = tool
        self.issueURL = issueURL
    }
}

public struct ProjectsResult: Codable, Sendable, Equatable {
    public var projects: [ProjectInfo]
    /// The address of an issue of the chief's own repo, as `ProjectInfo.issueURL`.
    public var chiefIssueURL: String?

    enum CodingKeys: String, CodingKey {
        case projects
        case chiefIssueURL = "chief_issue_url"
    }
}

public struct TopicRecord: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var title: String
    public var status: String
    public var lead: String?
    public var project: String?
    public var workflow: String?
    public var issue: Int?
    public var createdAt: String?
    public var closedAt: String?
    /// When the post last moved up: a lead turn an owner message reached with a reply, an `ask` from its lead or a worker, or
    /// `topic.done`; nil until then.
    public var bumpedAt: String?
    /// The workers the topic lists, `<node>/<name>`.
    public var participants: [TopicParticipant]?
    /// A worker that has ended left a question here; nil from a node that does not say.
    public var waitingOnOwner: Bool?

    enum CodingKeys: String, CodingKey {
        case id, title, status, lead, project, workflow, issue, participants
        case waitingOnOwner = "waiting_on_owner"
        case createdAt = "created_at"
        case closedAt = "closed_at"
        case bumpedAt = "bumped_at"
    }

    public init(id: String, title: String, status: String = "open", lead: String? = nil,
                project: String? = nil, workflow: String? = nil, issue: Int? = nil,
                createdAt: String? = nil, closedAt: String? = nil, bumpedAt: String? = nil) {
        self.id = id
        self.title = title
        self.status = status
        self.lead = lead
        self.project = project
        self.workflow = workflow
        self.issue = issue
        self.createdAt = createdAt
        self.closedAt = closedAt
        self.bumpedAt = bumpedAt
    }
}

public struct TopicsResult: Codable, Sendable, Equatable {
    public var topics: [TopicRecord]
}

/// One line of a topic's log (`topic.log`). The app reads only its `message` lines.
public struct TopicLogLine: Codable, Sendable, Equatable {
    public var n: Int
    public var kind: String
    public var time: String?
    /// A message's id; a post's own text is the row `post/<topic id>`.
    public var id: String?
    /// `operator`, or `<node>/<session>`.
    public var from: String?
    public var fromSession: String?
    /// `operator`, or `<node>/<session>` the message went to.
    public var toSession: String?
    public var text: String?
    /// A worker's reply: the transcript entries of its turn.
    public var entries: TopicEntries?

    enum CodingKeys: String, CodingKey {
        case n, kind, time, id, from, text, entries
        case fromSession = "from_session"
        case toSession = "to_session"
    }

    public init(n: Int, kind: String = "message", time: String? = nil, id: String? = nil, from: String? = nil,
                fromSession: String? = nil, toSession: String? = nil, text: String? = nil, entries: TopicEntries? = nil) {
        self.n = n
        self.kind = kind
        self.time = time
        self.id = id
        self.from = from
        self.fromSession = fromSession
        self.toSession = toSession
        self.text = text
        self.entries = entries
    }
}

/// Entries `first` to `last` of a session's transcript.
public struct TopicEntries: Codable, Sendable, Equatable {
    public var first: Int
    public var last: Int

    public init(first: Int, last: Int) {
        self.first = first
        self.last = last
    }
}

/// A worker a topic lists.
public struct TopicParticipant: Codable, Sendable, Equatable {
    public var session: String
    public var harness: String?
    public var agent: String?

    public init(session: String, harness: String? = nil, agent: String? = nil) {
        self.session = session
        self.harness = harness
        self.agent = agent
    }
}

public struct TopicLogResult: Codable, Sendable, Equatable {
    public var id: String
    public var lines: [TopicLogLine]
    public var last: Int
    public var more: Bool?
}

/// A topic's short lines (`topic.summary`), oldest first.
public struct TopicSummary: Codable, Sendable, Equatable {
    /// `ok`, `none` (the node has no summarizer), `off` (off for the topic's project) or `down` (the summarizer failed).
    public var state: String
    public var lines: [SummaryLine]
}

/// One line of a topic's summary.
public struct SummaryLine: Codable, Sendable, Equatable, Identifiable {
    /// The report's row number in the topic's log.
    public var n: Int
    /// The report's sender, `<node>/<session>`; nil on a line op wrote itself.
    public var from: String?
    /// Empty while the line is not made.
    public var text: String
    public var id: Int { n }
}

/// The answer of `start` and `resume`: the session's name and where it stands.
public struct StartResult: Codable, Sendable, Equatable {
    public var name: String
    public var state: String?
    public var reason: String?
    public var dir: String?
}

/// One of the chief's active goals (`goal.ls`).
public struct Goal: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var text: String
    public var createdAt: String?

    enum CodingKeys: String, CodingKey {
        case id, text
        case createdAt = "created_at"
    }

    public init(id: String, text: String, createdAt: String? = nil) {
        self.id = id
        self.text = text
        self.createdAt = createdAt
    }
}

public struct GoalsResult: Codable, Sendable, Equatable {
    public var goals: [Goal]

    public init(goals: [Goal]) { self.goals = goals }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        goals = try c.decodeIfPresent([Goal].self, forKey: .goals) ?? []
    }
}

/// A request the node refused (`refusals`): who asked, for what, and whether it was later allowed.
public struct Refusal: Codable, Sendable, Equatable, Identifiable {
    public var at: String
    public var caller: String
    public var method: String
    public var target: String
    public var outcome: String
    public var handledAt: String?

    public var id: String { "\(at)|\(caller)|\(method)|\(target)" }

    enum CodingKeys: String, CodingKey {
        case at, caller, method, target, outcome
        case handledAt = "handled_at"
    }

    public init(at: String, caller: String, method: String, target: String, outcome: String, handledAt: String? = nil) {
        self.at = at
        self.caller = caller
        self.method = method
        self.target = target
        self.outcome = outcome
        self.handledAt = handledAt
    }
}

public struct RefusalsResult: Codable, Sendable, Equatable {
    public var refusals: [Refusal]

    public init(refusals: [Refusal]) { self.refusals = refusals }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        refusals = try c.decodeIfPresent([Refusal].self, forKey: .refusals) ?? []
    }
}
