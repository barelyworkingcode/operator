import Foundation

/// An in-process page: answers the same frames a real page does, from a small invented mesh.
/// It backs tests, SwiftUI previews and the app's demo mode, and it is the reference for what the
/// client expects of the wire.
public actor MockPage {
    struct Sess {
        var row: SessionRow
        var entries: [TranscriptEntry] = []
        var ring = Data()
    }

    private var nodes: [NodeInfo]
    private var usage: [UsageReading] = []
    private var sessions: [String: [String: Sess]] = [:] // node -> name -> session
    var asks: [Ask] = []
    var subscribers: [UUID: Subscriber] = [:]
    private var messageSeq = 0
    /// How the harness rewrites a sent message before the transcript holds it; none by default.
    public var rewriteEcho: (@Sendable (String) -> String)?
    private func echoText(_ t: String) -> String { rewriteEcho?(t) ?? t }
    public private(set) var received: [String] = [] // every frame a client sent, for tests
    var projects: [ProjectInfo] = []
    var chiefIssueURL: String?
    var topics: [String: TopicRecord] = [:]
    var topicLogs: [String: [TopicLogLine]] = [:] // topic -> its message lines
    var summaries: [String: TopicSummary] = [:] // topic -> its summary once every line is made
    var summaryMade: [String: Int] = [:] // topic -> how many lines are made
    var summaryTake = 1 // counts the redos, from the second in the made text
    var startSeq = 0
    var topicSeq = 0
    var imageBytes: [String: Data] = [:] // "node/session/id" -> bytes
    var imageReads = 0
    var callReads = 0
    var calls: [String: ToolCallDetails] = [:] // "node/session/n"
    var goals: [Goal] = []
    var refusals: [Refusal] = []
    var mockups: [MockupPane] = []
    var mockupSeq = 0

    struct Subscriber {
        let send: @Sendable (String) -> Void
        var changes: [String: String] = [:] // stream id -> node
        var nodesFollow: String?
        var usageFollow: String?
        var mockupsFollow: String?
        var terminals: [String: SessionRef] = [:] // stream id -> session
        var input: Set<String> = []
    }

    public init(nodes: [NodeInfo] = []) {
        self.nodes = nodes
    }

    // MARK: seeding

    /// The in-flight text every `transcript` answer carries.
    public func setStreaming(_ text: String?) { streaming = text }
    private var streaming: String?

    public func add(_ row: SessionRow, node: String = "local", entries: [TranscriptEntry] = [], ring: String = "") {
        sessions[node, default: [:]][row.name] = Sess(row: row, entries: entries, ring: Data(ring.utf8))
    }

    public func appendEntry(_ ref: SessionRef, _ entry: TranscriptEntry) {
        guard var s = sessions[ref.node]?[ref.name] else { return }
        s.entries.append(entry)
        sessions[ref.node]?[ref.name] = s
        notify(node: ref.node, kind: "transcript", session: ref.name)
    }

    /// A stored image of a session's message, as the node holds it.
    public func addImage(_ ref: SessionRef, id: String, bytes: Data) {
        imageBytes["\(ref)/\(id)"] = bytes
    }

    /// What `transcript` with `call` answers for the entry `n` (a tool entry the session holds).
    public func addCall(_ ref: SessionRef, n: Int, _ d: ToolCallDetails) {
        calls["\(ref)/\(n)"] = d
    }

    public var imageReadCount: Int { imageReads }
    public var callReadCount: Int { callReads }

    public func addAsk(_ a: Ask) {
        asks.append(a)
    }

    /// A session asks a question, as `op ask` does.
    public func ask(_ ref: SessionRef, id: String, question: String, recommendation: String?) {
        guard var s = sessions[ref.node]?[ref.name] else { return }
        let q = Question(id: id, question: question, recommendation: recommendation, askedAt: WireTime.format(Date()))
        var qs = s.row.questions ?? []
        qs.append(q)
        s.row.questions = qs
        s.row.latestQuestion = q
        s.row.pendingQuestions = qs.count
        s.row.stateRaw = SessionState.needsYou.raw
        sessions[ref.node]?[ref.name] = s
        notify(node: ref.node, kind: "status", session: ref.name)
    }

    /// A busy session ends its turn with a reply.
    public func reply(_ ref: SessionRef, text: String) {
        guard var s = sessions[ref.node]?[ref.name] else { return }
        s.entries.append(TranscriptEntry(n: s.entries.count + 1, kind: "assistant", text: text))
        s.row.stateRaw = SessionState.idle.raw
        s.row.lastLine = text.split(separator: "\n").last.map(String.init)
        s.row.since = WireTime.format(Date())
        sessions[ref.node]?[ref.name] = s
        if let tid = s.row.leadOf, var rec = topics[tid] {
            appendLog(tid, from: "\(ref)", fromSession: ref.name, id: "reply/\(ref.name)/\(s.entries.count)", text: text)
            rec.bumpedAt = WireTime.format(Date())
            topics[tid] = rec
        }
        notify(node: ref.node, kind: "transcript", session: ref.name)
        notify(node: ref.node, kind: "status", session: ref.name)
    }

    /// A topic as `topic.ls` lists it. With `post`, its log starts with the post row from `from`, as `op topic new --post` writes it.
    public func addTopic(_ rec: TopicRecord, post: String? = nil, from: String = "operator") {
        topics[rec.id] = rec
        if let post { appendLog(rec.id, from: from, id: "post/\(rec.id)", text: post, at: WireTime.parse(rec.createdAt) ?? Date()) }
    }

    /// A `message` line in a topic's log.
    public func logMessage(topic: String, from: String, fromSession: String? = nil, toSession: String? = nil, text: String,
                           entries: TopicEntries? = nil, at: Date = Date()) {
        appendLog(topic, from: from, fromSession: fromSession, toSession: toSession, text: text, entries: entries, at: at)
    }

    private func appendLog(_ tid: String, from: String, fromSession: String? = nil, toSession: String? = nil, id: String? = nil,
                           text: String, entries: TopicEntries? = nil, at: Date = Date()) {
        let n = (topicLogs[tid]?.last?.n ?? 0) + 1
        topicLogs[tid, default: []].append(TopicLogLine(n: n, time: WireTime.format(at), id: id, from: from, fromSession: fromSession,
                                                        toSession: toSession, text: text, entries: entries))
    }

    /// The node's owner wake for open topic `tid`: a post with no lead gets one, whose first message is the post from its
    /// author; an ended lead resumes. Nil when there is no lead to wake.
    private func wakeLead(_ tid: String) -> String? {
        guard var rec = topics[tid], rec.status == "open" else { return nil }
        if let lead = rec.lead, !lead.isEmpty {
            guard var s = sessions["local"]?[lead] else { return nil }
            if !s.row.state.isLive {
                s.row.stateRaw = SessionState.idle.raw
                s.row.reason = "ready"
                sessions["local"]?[lead] = s
            }
            return lead
        }
        guard let post = topicLogs[tid]?.first(where: { $0.id == "post/\(tid)" }) else { return nil }
        topicSeq += 1
        let lead = "lead-\(topicSeq)"
        rec.lead = lead
        topics[tid] = rec
        let first = TranscriptEntry(n: 1, kind: "user", text: post.text, from: post.from == "operator" ? "local/operator" : post.from,
                                    role: post.from == "operator" ? "operator" : "chief")
        sessions["local", default: [:]][lead] = Sess(row: SessionRow(name: lead, state: .idle, tool: "claude", title: rec.title, role: "chief",
                                                                     leadOf: tid, since: WireTime.format(Date())),
                                                    entries: [first])
        return lead
    }

    /// Sets the `usage` reading and sends it to every follower.
    public func setUsage(_ tools: [UsageReading]) {
        usage = tools
        let v = try! JSONValue(encoding: UsageResult(tools: tools))
        for sub in subscribers.values {
            if let id = sub.usageFollow { sub.send(Self.frame(["id": .string(id), "event": v])) }
        }
    }

    public func setOnline(_ node: String, _ online: Bool) {
        guard let i = nodes.firstIndex(where: { $0.name == node }) else { return }
        nodes[i].online = online
        let list = nodes
        for sub in subscribers.values {
            if let id = sub.nodesFollow { sub.send(Self.frame(["id": .string(id), "event": try! JSONValue(encoding: NodesResult(nodes: list))])) }
        }
    }

    public func row(_ ref: SessionRef) -> SessionRow? { sessions[ref.node]?[ref.name]?.row }
    public func transcript(_ ref: SessionRef) -> [TranscriptEntry] { sessions[ref.node]?[ref.name]?.entries ?? [] }

    // MARK: connections

    public func connect() -> MockConnection {
        let conn = MockConnection(page: self)
        return conn
    }

    func attach(_ id: UUID, send: @escaping @Sendable (String) -> Void) {
        subscribers[id] = Subscriber(send: send)
    }

    func detach(_ id: UUID) {
        subscribers[id] = nil
    }

    func handle(_ text: String, from conn: UUID) {
        received.append(text)
        guard let sub = subscribers[conn],
              case .object(let f)? = try? JSONDecoder.op.decode(JSONValue.self, from: Data(text.utf8)),
              let id = f["id"]?.stringValue else { return }
        let out = sub.send

        if let type = f["type"]?.stringValue {
            handleStreamFrame(type: type, id: id, frame: f, conn: conn)
            return
        }
        let node = f["node"]?.stringValue ?? "local"
        let method = f["method"]?.stringValue ?? ""
        let params = f["params"] ?? .object([:])

        func answer(_ v: JSONValue) { out(Self.frame(["id": .string(id), "result": v])) }
        func fail(_ code: String, _ msg: String) {
            out(Self.frame(["id": .string(id), "error": .object(["code": .string(code), "message": .string(msg)])]))
        }

        if method == "nodes" {
            let list = try! JSONValue(encoding: NodesResult(nodes: nodes))
            if params["follow"]?.boolValue == true {
                subscribers[conn]?.nodesFollow = id
                out(Self.frame(["id": .string(id), "event": list]))
            } else {
                answer(list)
            }
            return
        }
        if method == "usage" {
            let v = try! JSONValue(encoding: UsageResult(tools: usage))
            if params["follow"]?.boolValue == true {
                subscribers[conn]?.usageFollow = id
                out(Self.frame(["id": .string(id), "event": v]))
            } else {
                answer(v)
            }
            return
        }
        if method == "mockups" {
            if params["follow"]?.boolValue == true {
                subscribers[conn]?.mockupsFollow = id
                out(Self.frame(["id": .string(id), "event": try! JSONValue(encoding: MockupsEvent(panes: mockups))]))
            } else if let pane = params["renew"]?.stringValue {
                guard let i = mockups.firstIndex(where: { $0.id == pane }) else { return fail("not_found", "no such mockup pane") }
                mockupSeq += 1
                mockups[i].url = Self.mockupURL(slug: mockups[i].slug, seq: mockupSeq)
                answer(.object(["url": .string(mockups[i].url)]))
                notifyMockups()
            } else {
                fail("bad_params", "mockups params are exactly one of {\"follow\": true}, {\"renew\": \"<pane>\"} or {\"close\": \"<pane>\"}")
            }
            return
        }
        guard node == "local" || nodes.contains(where: { $0.name == node && $0.online }) else {
            fail("failed", "node \(node) is not reachable")
            return
        }
        var name = params["name"]?.stringValue ?? ""
        // `send` to `chief` in a topic is the owner wake: it reaches the topic's lead, started or resumed first.
        let viaTopic = method == "send" && name == "chief" ? params["topic"]?.stringValue : nil
        if let viaTopic {
            guard let lead = wakeLead(viaTopic) else { return fail("session_exited", "topic \(viaTopic)'s PM is unavailable") }
            name = lead
        } else if name == "chief", sessions[node]?["chief"] == nil, let live = sessions[node]?.values.first(where: {
            $0.row.role == "chief" && ($0.row.leadOf ?? "").isEmpty && $0.row.state.isLive
        }) {
            // As the node resolves the alias: a session named `chief` first, else the live chief that leads no topic.
            name = live.row.name
        }
        let ref = SessionRef(node: node, name: name)

        switch method {
        case "ps":
            let rows = (sessions[node] ?? [:]).values.map(\.row).sorted { $0.name < $1.name }
            answer(try! JSONValue(encoding: PSResult(sessions: rows)))
        case "changes":
            subscribers[conn]?.changes[id] = node
            out(Self.frame(["id": .string(id), "event": .object(["kind": .string("sync")])]))
        case "transcript" where params["call"] != nil:
            guard let s = sessions[node]?[name] else { return fail("not_found", "no session \(name)") }
            let n = params["call"]?.intValue ?? 0
            guard let e = s.entries.first(where: { $0.n == n }), e.kind == "tool" else {
                return fail("not_found", "entry \(n) is not a tool call")
            }
            callReads += 1
            var obj = (try! JSONValue(encoding: e)).objectValue ?? [:]
            if let d = calls["\(ref)/\(n)"] {
                obj["input"] = .string(d.input)
                obj["output"] = .string(d.output)
                obj["failed"] = .bool(d.failed)
                obj["pending"] = .bool(d.pending)
            }
            answer(.object(["name": .string(name), "entries": .array([.object(obj)]), "first": .int(Int64(n)), "last": .int(Int64(n)),
                            "total": .int(Int64(s.entries.count))]))
        case "image":
            guard sessions[node]?[name] != nil else { return fail("not_found", "no session \(name)") }
            let iid = params["id"]?.stringValue ?? ""
            guard let bytes = imageBytes["\(ref)/\(iid)"] else { return fail("not_found", "no image \(iid)") }
            imageReads += 1
            let mime = ImageAttachment.detectMIME(bytes) ?? "image/png"
            answer(.object(["id": .string(iid), "name": .string(iid), "type": .string(mime),
                            "bytes": .int(Int64(bytes.count)), "data": .string(bytes.base64EncodedString())]))
        case "transcript":
            guard let s = sessions[node]?[name] else { return fail("not_found", "no session \(name)") }
            let after = params["after"]?.intValue ?? 0
            let limit = params["limit"]?.intValue ?? 200
            let before = params["before"]?.intValue ?? 0
            let fold = params["fold_subagents"]?.boolValue ?? false
            let parent = params["parent"]?.stringValue
            if fold && parent != nil && !(parent?.isEmpty ?? true) {
                return fail("bad_params", "parent and fold_subagents exclude each other")
            }
            let eligible: [TranscriptEntry]
            var subs: [String: SubagentSummary]? = nil
            if let parent, !parent.isEmpty {
                eligible = s.entries.filter { $0.parent == parent && $0.n > after && (before == 0 || $0.n < before) }
            } else if fold {
                var map: [String: SubagentSummary] = [:]
                var parentTypes: [String: String] = [:]
                for e in s.entries {
                    if let cid = e.callID, let st = e.subagent { parentTypes[cid] = st }
                }
                for e in s.entries {
                    guard let pid = e.parent, !pid.isEmpty else { continue }
                    var cur = map[pid] ?? SubagentSummary(type: parentTypes[pid])
                    cur.entries += 1
                    if e.kind == "tool" {
                        cur.calls += 1
                        cur.lastTool = e.text
                        cur.lastToolN = e.n
                    }
                    if e.kind == "assistant", let txt = e.text {
                        cur.bytes += txt.utf8.count
                    }
                    cur.last = max(cur.last ?? 0, e.n)
                    map[pid] = cur
                }
                if !map.isEmpty { subs = map }
                eligible = s.entries.filter { ($0.parent ?? "").isEmpty && $0.n > after && (before == 0 || $0.n < before) }
            } else {
                eligible = s.entries.filter { $0.n > after && (before == 0 || $0.n < before) }
            }
            let page = Array(eligible.suffix(limit))
            let gap = after > 0 && eligible.count > limit
            let hasEarlier = (page.first?.n ?? 0) > 1
            let t = TranscriptPage(name: name, state: s.row.stateRaw, entries: page, first: page.first?.n ?? 0,
                                   last: page.last?.n ?? 0, total: s.entries.count,
                                   folded: fold ? true : nil, gap: gap ? true : nil,
                                   hasEarlier: hasEarlier ? true : nil, subagents: subs, streaming: streaming)
            answer(try! JSONValue(encoding: t))
        case "send":
            guard var s = sessions[node]?[name] else { return fail("not_found", "no session \(name)") }
            guard s.row.state.isLive else { return fail("session_exited", "session \(node)/\(name) has exited") }
            let text = params["text"]?.stringValue ?? ""
            let rawImages: [JSONValue]
            if case .array(let a) = params["images"] { rawImages = a } else { rawImages = [] }
            if rawImages.isEmpty && text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                return fail("bad_params", "the message is empty")
            }
            if rawImages.count > ImageAttachment.maxCount {
                return fail("bad_params", "a message takes at most \(ImageAttachment.maxCount) images; this one has \(rawImages.count)")
            }
            messageSeq += 1
            let mid = String(format: "m-%06d", messageSeq)
            var storedImages: [ImageInfo] = []
            var totalBytes = 0
            for (idx, item) in rawImages.enumerated() {
                let label = item["name"]?.stringValue ?? "image-\(idx + 1)"
                guard let b64 = item["data"]?.stringValue, let data = Data(base64Encoded: b64) else {
                    return fail("bad_params", "image \(label) has invalid base64 data")
                }
                guard let mime = ImageAttachment.detectMIME(data) else {
                    return fail("bad_params", "image \(label) is not a supported image type")
                }
                totalBytes += data.count
                if totalBytes > ImageAttachment.maxTotalBytes {
                    return fail("bad_params", "the images are \(totalBytes) bytes in all; the cap is \(ImageAttachment.maxTotalBytes) bytes (700 KiB) for all images in one message")
                }
                let iid = "\(mid)-\(idx + 1)"
                imageBytes["\(ref)/\(iid)"] = data
                storedImages.append(ImageInfo(id: iid, name: label, type: mime, bytes: data.count))
            }
            let before = s.row.stateRaw
            if s.row.isTerminal {
                sessions[node]?[name] = s
                typeInto(ref, Data((text + "\r").utf8))
                answer(.object(["name": .string(name), "message_id": .string(mid), "state_before": .string(before), "state_after": .string(before)]))
                return
            }
            s.entries.append(TranscriptEntry(n: s.entries.count + 1, kind: "user", text: echoText(text), from: "\(node)/operator", role: "operator",
                                             images: storedImages.isEmpty ? nil : storedImages))
            s.row.stateRaw = SessionState.busy.raw
            sessions[node]?[name] = s
            var res: [String: JSONValue] = [
                "name": .string(name), "message_id": .string(mid),
                "state_before": .string(before), "state_after": .string("busy"),
            ]
            if !storedImages.isEmpty {
                res["images"] = try! JSONValue(encoding: storedImages)
            }
            answer(.object(res))
            if let viaTopic { appendLog(viaTopic, from: "operator", text: text) }
            notify(node: node, kind: "transcript", session: name)
            notify(node: node, kind: "status", session: name)
        case "answer":
            guard var s = sessions[node]?[name] else { return fail("not_found", "no session \(name)") }
            let qid = params["id"]?.stringValue ?? ""
            guard var qs = s.row.questions, let i = qs.firstIndex(where: { $0.id == qid }) else {
                return fail("not_found", "no pending question \(qid)")
            }
            qs.remove(at: i)
            s.row.questions = qs.isEmpty ? nil : qs
            s.row.latestQuestion = qs.last
            s.row.pendingQuestions = qs.count
            if params["dismiss"]?.boolValue != true {
                let text = params["text"]?.stringValue ?? ""
                s.entries.append(TranscriptEntry(n: s.entries.count + 1, kind: "user", text: text, from: "\(node)/operator", role: "operator"))
                s.row.stateRaw = qs.isEmpty ? SessionState.busy.raw : SessionState.needsYou.raw
            } else if qs.isEmpty {
                s.row.stateRaw = SessionState.idle.raw
            }
            sessions[node]?[name] = s
            answer(.object(["name": .string(name), "id": .string(qid)]))
            notify(node: node, kind: "status", session: name)
            notify(node: node, kind: "transcript", session: name)
        case "project.ls":
            answer(try! JSONValue(encoding: ProjectsResult(projects: node == "local" ? projects : [],
                                                              chiefIssueURL: node == "local" ? chiefIssueURL : nil)))
        case "start":
            let project = params["project"]?.stringValue
            let tool = params["tool"]?["name"]?.stringValue
            guard let base = project ?? tool else { return fail("bad_params", "start params from the page are {\"project\"} or {\"dir\", \"tool\"}") }
            if let project, !projects.contains(where: { $0.name == project }) { return fail("not_found", "no project \(project)") }
            startSeq += 1
            let new = "\(base)-\(startSeq)"
            sessions[node, default: [:]][new] = Sess(row: SessionRow(name: new, state: .idle, tool: tool ?? "claude", since: WireTime.format(Date())))
            answer(.object(["name": .string(new), "state": .string("idle"), "reason": .string("ready")]))
            notify(node: node, kind: "status", session: new)
        case "resume":
            guard var s = sessions[node]?[name] else { return fail("not_found", "no session \(name)") }
            guard !s.row.state.isLive else { return fail("failed", "session \(node)/\(name) is running") }
            s.row.stateRaw = SessionState.idle.raw
            s.row.reason = "ready"
            sessions[node]?[name] = s
            answer(.object(["name": .string(name), "state": .string("idle"), "reason": .string("ready")]))
            notify(node: node, kind: "status", session: name)
        case "topic.ls":
            let list = node == "local" ? Array(topics.values).sorted { $0.id < $1.id } : []
            answer(try! JSONValue(encoding: TopicsResult(topics: list)))
        case "topic.new":
            let title = (params["title"]?.stringValue ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            guard !title.isEmpty else { return fail("bad_params", "topic.new title must not be empty") }
            let workflow = params["workflow"]?.stringValue
            let issue = params["issue"]?.intValue
            let brief = params["brief"]?.stringValue
            if brief != nil, workflow != nil || issue != nil {
                return fail("bad_params", "--brief and --workflow give the first message twice; use one")
            }
            if let brief, brief.isEmpty || brief.utf8.count > 65536 {
                return fail("bad_params", "brief must be valid UTF-8 of 1 to 65536 bytes")
            }
            if (workflow != nil) != (issue != nil) {
                return fail("bad_params", "--workflow and --issue must be given together")
            }
            if let workflow, workflow.isEmpty {
                return fail("bad_params", "workflow must not be empty")
            }
            if let issue, issue <= 0 {
                return fail("bad_params", "issue must be a positive integer")
            }
            var quote: PostQuote?
            if let q = params["quote"]?.objectValue {
                guard brief != nil, let post = q["post"]?.stringValue, let n = q["n"]?.intValue, let text = q["text"]?.stringValue,
                      let row = topicLogs[post]?.first(where: { $0.n == n && $0.kind == "message" }),
                      (row.text ?? "").range(of: text, options: .literal) != nil
                else {
                    return fail("bad_params", "quote must name a message row of this node's topics and hold 1 to 4096 bytes of its text")
                }
                quote = PostQuote(post: post, n: n, from: row.from ?? "operator", text: text)
            }
            topicSeq += 1
            let tid = (workflow != nil && issue != nil) ? "\(workflow!)-\(issue!)" : String(format: "00000000-%06x", topicSeq)
            let lead = "lead-\(topicSeq)"
            let now = WireTime.format(Date())
            let rec = TopicRecord(id: tid, title: title, status: "open", lead: lead, workflow: workflow, issue: issue, createdAt: now)
            topics[tid] = rec
            sessions["local", default: [:]][lead] = Sess(row: SessionRow(
                name: lead, state: .idle, tool: "claude", title: title, role: "chief", leadOf: tid, since: now
            ), entries: brief.map { [TranscriptEntry(n: 1, kind: "user", text: $0, from: "local/operator", role: "operator", quote: quote)] } ?? [])
            answer(try! JSONValue(encoding: rec))
            notify(node: "local", kind: "status", session: lead)
        case "topic.log":
            let tid = params["id"]?.stringValue ?? ""
            guard topics[tid] != nil else { return fail("not_found", "no such topic \(tid)") }
            let after = params["after"]?.intValue ?? 0
            let lines = Array((topicLogs[tid] ?? []).filter { $0.n > after }.prefix(params["limit"]?.intValue ?? 200))
            answer(try! JSONValue(encoding: TopicLogResult(id: tid, lines: lines, last: lines.last?.n ?? after)))
        case "topic.summary":
            let tid = params["id"]?.stringValue ?? ""
            guard var sum = summaries[tid] else { return fail("failed", "the mock page has no summary of \(tid)") }
            if params["redo"]?.boolValue == true {
                summaryTake += 1
                summaryMade[tid] = 0
            }
            summaryMade[tid, default: 0] += 1
            for (k, i) in sum.lines.indices.filter({ sum.lines[$0].from != nil }).enumerated() {
                let text = summaryTake > 1 ? "Take \(summaryTake): \(sum.lines[i].text)" : sum.lines[i].text
                sum.lines[i].text = k < summaryMade[tid]! ? text : ""
            }
            answer(try! JSONValue(encoding: sum))
        case "topic.done":
            guard node == "local" else { return fail("bad_params", "topic.done runs on the local node") }
            let tid = params["id"]?.stringValue ?? ""
            guard !tid.isEmpty else { return fail("bad_params", "topic.done requires id") }
            let hasSession = sessions.values.contains { $0.values.contains { $0.row.topic == tid || $0.row.leadOf == tid } }
            guard var rec = topics[tid] ?? (hasSession ? TopicRecord(id: tid, title: tid, status: "open") : nil) else {
                return fail("not_found", "no such topic \(tid)")
            }
            rec.status = "done"
            rec.closedAt = WireTime.format(Date())
            rec.bumpedAt = rec.closedAt
            topics[tid] = rec
            for (n, map) in sessions {
                var updated = map
                var changed = false
                for (sname, var s) in map where (s.row.topic == tid || s.row.leadOf == tid) && s.row.state.isLive {
                    s.row.stateRaw = SessionState.exited.raw
                    s.row.reason = "topic_done"
                    updated[sname] = s
                    changed = true
                }
                if changed {
                    sessions[n] = updated
                    notify(node: n, kind: "status", session: "")
                }
            }
            answer(try! JSONValue(encoding: rec))
        case "topic.reopen":
            guard node == "local" else { return fail("forbidden", "the page closes and reopens only this node's topics") }
            let tid = params["id"]?.stringValue ?? ""
            guard var rec = topics[tid] else { return fail("not_found", "no such topic \(tid)") }
            rec.status = "open"
            rec.closedAt = nil
            topics[tid] = rec
            answer(try! JSONValue(encoding: rec))
            notify(node: "local", kind: "status", session: "")
        case "goal.ls":
            guard node == "local" else { return fail("forbidden", "the page lists only this node's goals") }
            answer(try! JSONValue(encoding: GoalsResult(goals: goals)))
        case "refusals":
            answer(try! JSONValue(encoding: RefusalsResult(refusals: node == "local" ? refusals : [])))
        case "slash":
            guard let s = sessions[node]?[name] else { return fail("not_found", "no session \(name)") }
            guard params["list"]?.boolValue == true else { return fail("failed", "the mock page lists commands only") }
            let claude = s.row.tool == "claude"
            let list = SlashList(name: name, adapter: claude ? "claude-stream-json" : "terminal", commands: Self.slashTable(claude: claude))
            answer(try! JSONValue(encoding: list))
        case "kill", "clear":
            guard let s = sessions[node]?[name] else { return fail("not_found", "no session \(name)") }
            if method == "clear", s.row.state.isLive || !s.row.isTerminal {
                return fail("failed", "\(node)/\(name) is not an ended terminal session")
            }
            sessions[node]?[name] = nil
            answer(.object(["name": .string(name), "state": .string("exited"), "reason": .string(method == "kill" ? "killed" : "cleared"), "trash": .string("trash/\(name)")]))
            notify(node: node, kind: "status", session: name)
        case "rename":
            guard var s = sessions[node]?[name] else { return fail("not_found", "no session \(name)") }
            let title = (params["title"]?.stringValue ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            guard !title.isEmpty else { return fail("bad_params", "rename needs a title") }
            s.row.title = title
            sessions[node]?[name] = s
            answer(.object(["name": .string(name), "title": .string(title)]))
            notify(node: node, kind: "status", session: name)
        case "asks":
            answer(try! JSONValue(encoding: AsksResult(asks: node == "local" ? asks : [])))
        case "approve":
            let aid = params["id"]?.stringValue ?? ""
            guard let i = asks.firstIndex(where: { $0.id == aid }) else { return fail("not_found", "no pending ask \(aid)") }
            guard params["kind"]?.stringValue == "no" else {
                return fail("login_needed", "This needs the operator.")
            }
            asks.remove(at: i)
            answer(.object(["id": .string(aid), "answer": .string("no")]))
        case "cancel", "stop":
            guard var s = sessions[node]?[name] else { return fail("not_found", "no session \(name)") }
            s.row.stateRaw = method == "stop" ? SessionState.exited.raw : SessionState.idle.raw
            s.row.reason = method == "stop" ? "stopped" : "cancelled"
            sessions[node]?[name] = s
            answer(.object(["name": .string(name)]))
            notify(node: node, kind: "status", session: name)
        case "terminal", "attach":
            guard let s = sessions[node]?[name] else { return fail("not_found", "no session \(name)") }
            if method == "terminal", !s.row.isTerminal {
                return out(Self.frame(["id": .string(id), "error": .object(["code": .string("failed"), "message": .string("\(node)/\(name) is not a terminal session"), "hint": .string("op attach \(node)/\(name)")])]))
            }
            guard s.row.hasTerminal else { return fail("failed", "\(name) is not in its terminal UI") }
            subscribers[conn]?.terminals[id] = ref
            if !s.ring.isEmpty { out(Self.frame(["id": .string(id), "data": .string(s.ring.base64EncodedString())])) }
            out(Self.frame(["id": .string(id), "event": .object(["kind": .string("attached"), "cols": .int(80), "rows": .int(24), "input": .bool(false)])]))
        default:
            if OperatorAPI.relayedMethods.contains(method) || AppContract.methods.contains(method) {
                fail("failed", "the mock page does not do \(method)")
            } else {
                fail("forbidden", "the page does not relay \(method)")
            }
        }
    }

    private func handleStreamFrame(type: String, id: String, frame: [String: JSONValue], conn: UUID) {
        guard var sub = subscribers[conn] else { return }
        if type == "end" {
            sub.changes[id] = nil
            if sub.nodesFollow == id { sub.nodesFollow = nil }
            if sub.usageFollow == id { sub.usageFollow = nil }
            sub.terminals[id] = nil
            subscribers[conn] = sub
            sub.send(Self.frame(["id": .string(id), "end": .bool(true)]))
            return
        }
        guard let ref = sub.terminals[id] else { return }
        switch type {
        case "control":
            switch frame["control"]?["kind"]?.stringValue {
            case "take":
                subscribers[conn]?.input.insert(id)
                sub.send(Self.frame(["id": .string(id), "event": .object(["kind": .string("input"), "on": .bool(true)])]))
            case "release":
                subscribers[conn]?.input.remove(id)
                sub.send(Self.frame(["id": .string(id), "event": .object(["kind": .string("input"), "on": .bool(false)])]))
            case "resize":
                let c = frame["control"]?["cols"] ?? .int(80), r = frame["control"]?["rows"] ?? .int(24)
                sub.send(Self.frame(["id": .string(id), "event": .object(["kind": .string("size"), "cols": c, "rows": r])]))
            case "detach":
                subscribers[conn]?.terminals[id] = nil
                sub.send(Self.frame(["id": .string(id), "end": .bool(true)]))
            default:
                break
            }
        case "data":
            guard sub.input.contains(id), let b64 = frame["data"]?.stringValue, let d = Data(base64Encoded: b64) else { return }
            typeInto(ref, d)
        default:
            break
        }
    }

    /// Ends every open `terminal`/`attach` stream of a session with an error frame and forgets it, as the node does
    /// when it drops a viewer that read too slowly. The socket stays open.
    public func dropTerminals(_ ref: SessionRef, code: String, message: String, hint: String = "") {
        for (conn, sub) in subscribers {
            for (sid, r) in sub.terminals where r == ref {
                subscribers[conn]?.terminals[sid] = nil
                subscribers[conn]?.input.remove(sid)
                sub.send(Self.frame(["id": .string(sid), "error": .object(["code": .string(code), "message": .string(message), "hint": .string(hint)])]))
            }
        }
    }

    /// A toy shell: echoes keys, answers Enter with a line and a prompt.
    private func typeInto(_ ref: SessionRef, _ keys: Data) {
        var out = Data()
        for b in keys {
            switch b {
            case 13: out.append(contentsOf: Array("\r\n\u{1b}[32mmock\u{1b}[0m$ ".utf8))
            case 127: out.append(contentsOf: [8, 32, 8])
            default: out.append(b)
            }
        }
        sessions[ref.node]?[ref.name]?.ring.append(out)
        for sub in subscribers.values {
            for (sid, r) in sub.terminals where r == ref {
                sub.send(Self.frame(["id": .string(sid), "data": .string(out.base64EncodedString())]))
            }
        }
    }

    private func notify(node: String, kind: String, session: String) {
        for sub in subscribers.values {
            for (sid, n) in sub.changes where n == node {
                sub.send(Self.frame(["id": .string(sid), "event": .object(["kind": .string(kind), "session": .string(session)])]))
            }
        }
    }

    static func frame(_ o: [String: JSONValue]) -> String {
        String(decoding: try! JSONEncoder.op.encode(JSONValue.object(o)), as: UTF8.self)
    }
}

public final class MockConnection: FrameConnection, @unchecked Sendable {
    public let incoming: AsyncThrowingStream<String, Error>
    private let continuation: AsyncThrowingStream<String, Error>.Continuation
    private let page: MockPage
    let id = UUID()

    init(page: MockPage) {
        self.page = page
        (incoming, continuation) = AsyncThrowingStream<String, Error>.makeStream()
    }

    func open() async {
        let k = continuation
        await page.attach(id) { k.yield($0) }
    }

    public func send(_ text: String) async throws {
        await page.handle(text, from: id)
    }

    public func close() {
        continuation.finish()
        let page = self.page, id = self.id
        Task { await page.detach(id) }
    }

    /// Ends the socket as a network drop would.
    public func drop() {
        continuation.finish(throwing: ClientError.connectionLost)
        let page = self.page, id = self.id
        Task { await page.detach(id) }
    }
}

public struct MockConnector: FrameConnector {
    public let page: MockPage
    public var label: String { "demo mesh" }

    public init(page: MockPage) {
        self.page = page
    }

    public func connect() async throws -> FrameConnection {
        let c = await page.connect()
        await c.open()
        return c
    }
}

/// The relayed methods and terminal controls of docs/app-api.json, as the app knows them.
public enum AppContract {
    public static let methods: Set<String> = [
        "answer", "approve", "asks", "asset", "attach", "cancel", "changes", "clear", "events", "goal.ls", "image",
        "kill", "project.ls", "project.put", "ps", "refusals", "rename", "resume", "schedule.ls", "schedule.rm", "send", "service.cancel",
        "service.list", "service.put", "service.result", "service.submit", "slash", "start", "stop", "terminal",
        "tools", "topic.done", "topic.log", "topic.ls", "topic.new", "topic.reopen", "topic.summary", "transcript",
    ]
}

extension MockPage {
    public func addProject(_ p: ProjectInfo) {
        projects.append(p)
    }

    public func setChiefIssueURL(_ url: String?) {
        chiefIssueURL = url
    }
}

extension MockPage {
    public func addGoal(_ g: Goal) {
        goals.append(g)
    }

    /// What `topic.summary` answers for `topic`, one more line made per call; without it the call fails.
    public func setSummary(topic: String, _ s: TopicSummary) {
        summaries[topic] = s
    }

    public func addRefusal(_ r: Refusal) {
        refusals.insert(r, at: 0)
    }

    /// Opens a mockup pane, as the chief's `mockup.open` does, and tells every follower.
    @discardableResult
    public func openMockup(slug: String, title: String) -> MockupPane {
        mockupSeq += 1
        let pane = MockupPane(id: "m\(mockups.count + 1)", slug: slug, title: title, url: Self.mockupURL(slug: slug, seq: mockupSeq))
        mockups.append(pane)
        notifyMockups()
        return pane
    }

    func notifyMockups() {
        let ev = try! JSONValue(encoding: MockupsEvent(panes: mockups))
        for sub in subscribers.values {
            if let sid = sub.mockupsFollow { sub.send(Self.frame(["id": .string(sid), "event": ev])) }
        }
    }

    static func mockupURL(slug: String, seq: Int) -> String {
        "/mockups/\(String(format: "%032x", seq))/\(slug)/index.html"
    }

    /// op's own rows, then a Claude session's tool rows; a terminal tool has op's rows alone.
    static func slashTable(claude: Bool) -> [SlashCommand] {
        let op = [
            SlashCommand(name: "cancel", summary: "Cancel the turn", source: "op"),
            SlashCommand(name: "stop", summary: "Stop the session", source: "op"),
        ]
        guard claude else { return op }
        return op + [
            SlashCommand(name: "clear", summary: "Clear the conversation"),
            SlashCommand(name: "compact", args: "optional", arg: "instructions", summary: "Compact the conversation"),
            SlashCommand(name: "context", summary: "Show context usage"),
        ]
    }
}

extension MockPage {
    public func setRewriteEcho(_ f: (@Sendable (String) -> String)?) {
        rewriteEcho = f
    }
}
