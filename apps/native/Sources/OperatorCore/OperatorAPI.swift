import Foundation

/// The relayed methods of `docs/app-api.json`, typed. Only the ones the app uses so far have a
/// function; `PageClient.call` reaches the rest.
public struct OperatorAPI: Sendable {
    public let client: PageClient

    public init(client: PageClient) {
        self.client = client
    }

    /// The methods this file calls through the relay. `AppContractTests` holds them to docs/app-api.json.
    public static let relayedMethods: Set<String> = [
        "ps", "transcript", "send", "answer", "asks", "approve", "cancel", "stop", "changes", "terminal", "attach", "start", "resume", "project.ls", "image", "topic.ls", "topic.new", "topic.done",
        "topic.log", "topic.summary",
        "slash", "kill", "rename", "clear", "topic.reopen", "goal.ls", "refusals",
    ]

    /// Answered by the page itself, not relayed; not in docs/app-api.json.
    public static let pageMethods: Set<String> = ["nodes", "usage", "mockups"]

    public func nodes() async throws -> [NodeInfo] {
        try await client.call("nodes", params: .object([:])).decode(NodesResult.self).nodes
    }

    /// The node list now, then each time it changes.
    public func followNodes() async -> AsyncThrowingStream<[NodeInfo], Error> {
        let s = await client.stream("nodes", params: .object(["follow": .bool(true)]))
        return s.items.compactMapThrowing { item in
            guard case .event(let v) = item else { return nil }
            return try v.decode(NodesResult.self).nodes
        }
    }

    /// The quota windows of the local node's tools now, then each time a reading changes. The page answers it.
    public func followUsage() async -> AsyncThrowingStream<[UsageReading], Error> {
        let s = await client.stream("usage", params: .object(["follow": .bool(true)]))
        return s.items.compactMapThrowing { item in
            guard case .event(let v) = item else { return nil }
            return try v.decode(UsageResult.self).tools
        }
    }

    public func ps(node: String) async throws -> [SessionRow] {
        try await client.call("ps", node: node, params: .object([:])).decode(PSResult.self).sessions
    }

    /// The tail (no bounds), the entries after `after`, or the `limit` entries before `before` (paging back).
    /// Pass `foldSubagents: true` for top-level folding, or `parent` to expand one subagent's child entries.
    public func transcript(_ ref: SessionRef, after: Int = 0, before: Int = 0, limit: Int = 200,
                           foldSubagents: Bool = false, parent: String? = nil) async throws -> TranscriptPage {
        var p: [String: JSONValue] = ["name": .string(ref.name), "limit": .int(Int64(limit))]
        if after > 0 { p["after"] = .int(Int64(after)) }
        if before > 0 { p["before"] = .int(Int64(before)) }
        if let parent, !parent.isEmpty {
            p["parent"] = .string(parent)
        } else if foldSubagents {
            p["fold_subagents"] = .bool(true)
        }
        return try await client.call("transcript", node: ref.node, params: .object(p)).decode(TranscriptPage.self)
    }

    /// One tool call in full. Errors are `DetailError`.
    public func toolCall(_ ref: SessionRef, index: Int) async throws -> ToolCallDetails {
        let v: JSONValue
        do {
            v = try await client.call("transcript", node: ref.node, params: .object(["name": .string(ref.name), "call": .int(Int64(index))]))
        } catch let e as WireError {
            throw e.code == "not_found" ? DetailError.notFound(e.message) : DetailError.page(e)
        }
        guard let page = try? v.decode(CallPage.self), let e = page.entries.first else { throw DetailError.badData }
        guard let input = e.input, let output = e.output else { throw DetailError.unavailable }
        return ToolCallDetails(input: input, output: output, failed: e.failed ?? false, pending: e.pending ?? false)
    }

    private struct CallPage: Decodable {
        struct Entry: Decodable {
            var input: String?
            var output: String?
            var failed: Bool?
            var pending: Bool?
        }
        var entries: [Entry]
    }

    /// The bytes of one stored image. Errors are `DetailError`.
    public func image(_ ref: SessionRef, id: String) async throws -> ImageData {
        let v: JSONValue
        do {
            v = try await client.call("image", node: ref.node, params: .object(["name": .string(ref.name), "id": .string(id)]))
        } catch let e as WireError {
            throw e.code == "not_found" ? DetailError.notFound(e.message) : DetailError.page(e)
        }
        guard let b64 = v["data"]?.stringValue else { throw DetailError.unavailable }
        guard let data = Data(base64Encoded: b64), let type = v["type"]?.stringValue else { throw DetailError.badData }
        return ImageData(info: ImageInfo(id: id, name: v["name"]?.stringValue ?? id, type: type, bytes: data.count), data: data)
    }

    /// With `topic`, the send goes to `chief` in that topic (`ref.name` is not sent): the node wakes the topic's lead first.
    public func send(_ ref: SessionRef, text: String, images: [ImageAttachment] = [], re: String? = nil, voice: Bool = false,
                     topic: String? = nil) async throws -> SendResult {
        var p: [String: JSONValue] = ["name": .string(ref.name), "text": .string(text)]
        if let topic {
            p["name"] = .string("chief")
            p["topic"] = .string(topic)
        }
        if !images.isEmpty {
            try ImageAttachment.validate(images)
            p["images"] = .array(images.map {
                .object(["name": .string($0.name), "data": .string($0.data.base64EncodedString())])
            })
        }
        if let re { p["re"] = .string(re) }
        if voice { p["voice"] = .bool(true) }
        return try await client.call("send", node: ref.node, params: .object(p)).decode(SendResult.self)
    }

    /// The page's quick answer: the same text its "Go with your recommendation" button sends.
    public static let recommendationText = "Go with your recommendation."

    public func answer(_ ref: SessionRef, question: String, text: String) async throws {
        _ = try await client.call("answer", node: ref.node, params: .object([
            "name": .string(ref.name), "id": .string(question), "text": .string(text),
        ]))
    }

    public func dismiss(_ ref: SessionRef, question: String) async throws {
        _ = try await client.call("answer", node: ref.node, params: .object([
            "name": .string(ref.name), "id": .string(question), "dismiss": .bool(true),
        ]))
    }

    public func asks(node: String = "local") async throws -> [Ask] {
        try await client.call("asks", node: node, params: .object([:])).decode(AsksResult.self).asks
    }

    /// `approve` with `no`. A yes needs the owner's passkey (the page's /asks/<id> ceremony), which the
    /// app does not hold; see docs/native-app/DESIGN.md, Approvals.
    public func allow(ask id: String, node: String = "local") async throws {
        _ = try await client.call("approve", node: node, params: .object(["id": .string(id), "kind": .string("yes")]))
    }

    public func deny(ask id: String, node: String = "local") async throws {
        _ = try await client.call("approve", node: node, params: .object(["id": .string(id), "kind": .string("no")]))
    }

    public func cancel(_ ref: SessionRef) async throws {
        _ = try await client.call("cancel", node: ref.node, params: .object(["name": .string(ref.name), "wait": .bool(false)]))
    }

    public func stop(_ ref: SessionRef) async throws {
        _ = try await client.call("stop", node: ref.node, params: .object(["name": .string(ref.name)]))
    }

    public func projects(node: String = "local") async throws -> [ProjectInfo] {
        try await client.call("project.ls", node: node, params: .object([:])).decode(ProjectsResult.self).projects
    }

    /// The whole `project.ls` answer: the projects and the chief's issue address.
    public func projectsResult(node: String = "local") async throws -> ProjectsResult {
        try await client.call("project.ls", node: node, params: .object([:])).decode(ProjectsResult.self)
    }

    /// `start` as the page sends it: a project by name (its folder and tool).
    public func start(project: String, node: String = "local") async throws -> StartResult {
        try await client.call("start", node: node, params: .object(["project": .string(project)])).decode(StartResult.self)
    }

    /// `start` in a folder with a tool (and optionally a named tool configuration).
    public func start(dir: String, tool: String, config: String? = nil, node: String = "local") async throws -> StartResult {
        var t: [String: JSONValue] = ["name": .string(tool)]
        if let config { t["config"] = .string(config) }
        return try await client.call("start", node: node, params: .object(["dir": .string(dir), "tool": .object(t)])).decode(StartResult.self)
    }

    public func resume(_ ref: SessionRef) async throws -> StartResult {
        try await client.call("resume", node: ref.node, params: .object(["name": .string(ref.name)])).decode(StartResult.self)
    }

    public func topics() async throws -> [TopicRecord] {
        try await client.call("topic.ls", node: "local", params: .object([:])).decode(TopicsResult.self).topics
    }

    /// Creates a new topic on the local/chief node with a lead PM (`lead: true`), as the page does. A `brief` is the lead's first message.
    public func createTopic(title: String, workflow: String? = nil, issue: Int? = nil, brief: String? = nil,
                            quote: PostQuote? = nil) async throws -> TopicRecord {
        var p: [String: JSONValue] = [
            "title": .string(title.trimmingCharacters(in: .whitespacesAndNewlines)),
            "lead": .bool(true),
        ]
        if let brief, !brief.isEmpty { p["brief"] = .string(brief) }
        if let workflow, !workflow.isEmpty { p["workflow"] = .string(workflow) }
        if let issue, issue > 0 { p["issue"] = .int(Int64(issue)) }
        if let quote {
            p["quote"] = .object(["post": .string(quote.post), "n": .int(Int64(quote.n)), "text": .string(quote.text)])
        }
        return try await client.call("topic.new", node: "local", params: .object(p)).decode(TopicRecord.self)
    }

    /// The lines of a topic's log after `after`, at most `limit`.
    public func topicLog(id: String, after: Int = 0, limit: Int = 1000) async throws -> TopicLogResult {
        var p: [String: JSONValue] = ["id": .string(id), "limit": .int(Int64(limit))]
        if after > 0 { p["after"] = .int(Int64(after)) }
        return try await client.call("topic.log", node: "local", params: .object(p)).decode(TopicLogResult.self)
    }

    /// The topic's short lines. Each call makes at most one missing line; `redo` drops the made ones first.
    public func topicSummary(id: String, redo: Bool = false) async throws -> TopicSummary {
        var p: [String: JSONValue] = ["id": .string(id)]
        if redo { p["redo"] = .bool(true) }
        return try await client.call("topic.summary", node: "local", params: .object(p)).decode(TopicSummary.self)
    }

    /// Closes a topic on the local/chief node (`topic.done`).
    public func closeTopic(id: String) async throws -> TopicRecord {
        try await client.call("topic.done", node: "local", params: .object(["id": .string(id)])).decode(TopicRecord.self)
    }

    /// Reopens a closed topic on the local/chief node (`topic.reopen`).
    public func reopenTopic(id: String) async throws -> TopicRecord {
        try await client.call("topic.reopen", node: "local", params: .object(["id": .string(id)])).decode(TopicRecord.self)
    }

    /// The session's command table (`slash` with `list: true`); it runs nothing.
    public func slashCommands(_ ref: SessionRef) async throws -> SlashList {
        try await client.call("slash", node: ref.node, params: .object(["name": .string(ref.name), "list": .bool(true)])).decode(SlashList.self)
    }

    /// Ends the session and moves its folder to the node's trash.
    public func kill(_ ref: SessionRef) async throws {
        _ = try await client.call("kill", node: ref.node, params: .object(["name": .string(ref.name)]))
    }

    /// Moves an ended terminal session to the node's trash.
    public func clear(_ ref: SessionRef) async throws {
        _ = try await client.call("clear", node: ref.node, params: .object(["name": .string(ref.name)]))
    }

    public func rename(_ ref: SessionRef, title: String) async throws {
        _ = try await client.call("rename", node: ref.node, params: .object(["name": .string(ref.name), "title": .string(title)]))
    }

    /// The chief's active goals; the page lists only its own node's.
    public func goals() async throws -> [Goal] {
        try await client.call("goal.ls", node: "local", params: .object([:])).decode(GoalsResult.self).goals
    }

    /// The node's recent refusals, the latest first.
    public func refusals(node: String = "local") async throws -> [Refusal] {
        try await client.call("refusals", node: node, params: .object([:])).decode(RefusalsResult.self).refusals
    }

    /// The open mockup panes now, then each time they change. The page answers it.
    public func followMockups() async -> AsyncThrowingStream<MockupsEvent, Error> {
        let s = await client.stream("mockups", params: .object(["follow": .bool(true)]))
        return s.items.compactMapThrowing { item in
            guard case .event(let v) = item else { return nil }
            return try v.decode(MockupsEvent.self)
        }
    }

    /// A fresh link for a pane whose token has ended (or is about to).
    public func renewMockup(pane: String) async throws -> String {
        let v = try await client.call("mockups", params: .object(["renew": .string(pane)]))
        guard let url = v["url"]?.stringValue else { throw ClientError.badFrame("mockups renew without url") }
        return url
    }

    public func changes(node: String) async -> AsyncThrowingStream<Change, Error> {
        let s = await client.stream("changes", node: node, params: .object([:]))
        return s.items.compactMapThrowing { item in
            guard case .event(let v) = item else { return nil }
            return Change(v)
        }
    }

    public func terminal(_ ref: SessionRef) async -> TerminalChannel {
        TerminalChannel(stream: await client.stream("terminal", node: ref.node, params: .object(["name": .string(ref.name)])))
    }

    /// The terminal of a chat tool running in its terminal UI (state `attached`), as the page's Terminal toggle: a
    /// follower, so keys wait for `take`.
    public func attach(_ ref: SessionRef) async -> TerminalChannel {
        TerminalChannel(stream: await client.stream("attach", node: ref.node, params: .object(["name": .string(ref.name)])))
    }
}

/// A terminal stream: the ring then live output, size and input controls, and the exit.
public struct TerminalChannel: Sendable {
    public enum Event: Sendable, Equatable {
        case output(Data)
        case waiting
        case attached(cols: Int, rows: Int)
        case size(cols: Int, rows: Int)
        case input(Bool)
    }

    let stream: OpenStream

    init(stream: OpenStream) {
        self.stream = stream
    }

    public var events: AsyncThrowingStream<Event, Error> {
        stream.items.compactMapThrowing { item in
            switch item {
            case .data(let d): return .output(d)
            case .event(let v):
                let cols = v["cols"]?.intValue ?? 0, rows = v["rows"]?.intValue ?? 0
                switch v["kind"]?.stringValue {
                case "attached": return .attached(cols: cols, rows: rows)
                case "size": return .size(cols: cols, rows: rows)
                case "input": return .input(v["on"]?.boolValue == true)
                case "waiting": return .waiting
                default: return nil
                }
            }
        }
    }

    /// Asks for keyboard input on this terminal stream.
    public func take() async {
        await stream.control(.take)
    }

    /// After `events` finished without an error: how the tool ended, or nil when the stream just ended.
    public var exit: TerminalExit? {
        guard let r = stream.result.result else { return nil }
        return TerminalExit(state: r["state"]?.stringValue, reason: r["reason"]?.stringValue, exitCode: r["exit_code"]?.intValue)
    }

    public func send(_ keys: Data) async { await stream.send(keys) }
    public func control(_ c: TerminalControl) async { await stream.control(c) }

    /// Detach, as closing the page's pane does.
    public func close() async {
        await stream.control(.detach)
        await stream.end()
    }

    /// End the stream without a detach: the node keeps the tool running, as after a dropped connection.
    public func drop() async { await stream.end() }
}

extension AsyncThrowingStream where Failure == Error {
    func compactMapThrowing<T: Sendable>(_ f: @escaping @Sendable (Element) throws -> T?) -> AsyncThrowingStream<T, Error> where Element: Sendable {
        let upstream = self
        return AsyncThrowingStream<T, Error> { k in
            let task = Task {
                do {
                    for try await e in upstream {
                        if let t = try f(e) { k.yield(t) }
                    }
                    k.finish()
                } catch {
                    k.finish(throwing: error)
                }
            }
            k.onTermination = { _ in task.cancel() }
        }
    }
}

extension AsyncThrowingStream where Failure == Error {
    func compactMapAsyncThrowing<T: Sendable>(_ f: @escaping @Sendable (Element) async throws -> T?) -> AsyncThrowingStream<T, Error> where Element: Sendable {
        let upstream = self
        return AsyncThrowingStream<T, Error> { k in
            let task = Task {
                do {
                    for try await e in upstream {
                        if let t = try await f(e) { k.yield(t) }
                    }
                    k.finish()
                } catch {
                    k.finish(throwing: error)
                }
            }
            k.onTermination = { _ in task.cancel() }
        }
    }
}
