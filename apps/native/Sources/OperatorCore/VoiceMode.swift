import Foundation

/// What Voice Mode's presence shows. Exactly one at a time.
public enum VoicePresenceState: String, Sendable, CaseIterable { case idle, listening, thinking, tools, speaking, delegating, confirm, asleep }

/// The turn-taking of Voice Mode as a value: inputs from the mic, the speaker and the session go in, actions for the
/// controller come out. It holds no clock, audio or wire.
public struct VoiceTurn: Sendable {
    public enum Input: Sendable, Equatable {
        case toggle, listen, mute, end
        /// The live transcript of this turn.
        case heard(String, at: TimeInterval)
        /// The controller's clock; ends the turn once `silence`, or `trailingSilence`, has passed with no new words.
        case tick(at: TimeInterval)
        case row(SessionRow)
        /// The latest transcript entry.
        case entry(kind: String, text: String)
        /// The assistant text since the last message sent, in whole sentences until `done`: the session is no longer busy.
        case reply(String, done: Bool)
        /// Speech finished.
        case spoken
        /// `session` is the session followed once live; nil when unknown.
        case connection(live: Bool, session: SessionRef? = nil)
        /// The user sends the held transcript; only when `canSendHeld`.
        case sendHeld
        /// The last send or answer reached the session.
        case delivered
        /// A send or a recognizer error.
        case failed
        /// The results of the last `.device` action, in its order.
        case device([DeviceResult])
    }

    public enum Earcon: String, Sendable { case listen, send, working, reconnect, error }

    /// `.send` (a spoken turn), `.sendResults` (the device results), `.answer` and `.newTopic` start a new turn: the controller clears its recognizer text.
    public enum Action: Sendable, Equatable {
        case send(String), sendResults(String), answer(id: String, text: String), newTopic
        case speak(String), stopSpeaking, openMic, closeMic, earcon(Earcon), ended
        /// Run these device requests on the phone, then apply `.device` with their results.
        case device([DeviceRequest])
    }

    /// Seconds without a new word that end a turn.
    public static let silence: TimeInterval = 2.5
    /// The same after a last word that leaves the sentence unfinished.
    public static let trailingSilence: TimeInterval = 5
    private static let trailingWords: Set<String> = ["and", "but", "or", "so", "because", "if", "the", "a", "an", "to", "of", "with", "for", "um", "uh"]
    /// Seconds between two working sounds while a reply is awaited, and before the first.
    public static let workingEvery: TimeInterval = 3
    /// New words while speaking that count as barge-in.
    public static let bargeInWords = 2
    public static let confirmText = "Yes, go ahead."
    public static let cancelText = "No, cancel that."
    public static let onScreen = "I've put the details on screen."

    public init() {}

    public private(set) var heard = ""
    public private(set) var pending: Question?
    /// The transcript not yet sent when the connection dropped; it is sent only by `.sendHeld`.
    public private(set) var held: String?
    /// The last send or answer the connection dropped, or that failed, before it was known to arrive.
    public private(set) var uncertainDelivery: String?

    public var canSendHeld: Bool { live && held != nil && heldSession == currentSession }

    public var presence: VoicePresenceState {
        if ended { return .idle }
        if !live { return .asleep }
        if pending != nil { return .confirm }
        if speaking { return .speaking }
        if runningDevice { return .tools }
        if lastKind == "tool", busy {
            return lastText.contains("op send chief") ? .delegating : .tools
        }
        if busy || waiting { return .thinking }
        if micOpen { return .listening }
        return .idle
    }

    private var ended = false
    private var live = true
    private var micOpen = false
    private var busy = false
    private var waiting = false
    private var speaking = false
    /// The goodbye is being spoken; Voice Mode ends after it.
    private var leaving = false
    private var lastKind = ""
    private var lastText = ""
    private var lastWordAt: TimeInterval = 0
    /// The last working sound, or the last tick that had no reason for one.
    private var quietAt: TimeInterval = 0
    private var bargeBase = 0
    private var announced: String?
    private var spokenReply: String?
    /// What may be said of the current reply so far, and how many of its sentences were.
    private var sayable = ""
    private var said = 0
    /// The user interrupted the current reply: the rest of it is not said.
    private var hushed = false
    /// The user interrupted and has sent nothing since: no working sound.
    private var interrupted = false
    /// The session's tool streams its reply, so it is said before the turn ends.
    private var streams = false
    private var sawReply = false
    private var runningDevice = false
    private var currentSession: SessionRef?
    private var heldSession: SessionRef?
    private var inFlight: String?

    public mutating func apply(_ input: Input) -> [Action] {
        if ended { return [] }
        switch input {
        case .toggle:
            if speaking { return interrupt() }
            if micOpen {
                if heard.isEmpty { return muteMic() }
                guard live, held == nil else { return [] }
                return finishTurn()
            }
            return listen()
        case .listen:
            return speaking ? interrupt() : listen()
        case .mute:
            return muteMic()
        case .end:
            ended = true
            let stop: [Action] = speaking ? [.stopSpeaking] : []
            speaking = false
            micOpen = false
            return stop + [.closeMic, .ended]
        case .heard(let text, let at):
            return hear(text, at: at)
        case .tick(let at):
            if waiting, live, !speaking, !interrupted, pending == nil, Self.isNoise(heard) {
                guard at - quietAt >= Self.workingEvery - 1e-9 else { return [] }
                quietAt = at
                return [.earcon(.working)]
            }
            quietAt = at
            guard live, held == nil, !Self.isNoise(heard), at - lastWordAt >= Self.silence(after: heard) - 1e-9 else { return [] }
            if speaking {
                // A spoken yes or no to a question answers it without waiting for the speech to end.
                guard pending != nil, Self.reply(to: heard) != nil else { return [] }
                speaking = false
                return [.stopSpeaking] + finishTurn()
            }
            return finishTurn()
        case .row(let row):
            return take(row)
        case .entry(let kind, let text):
            lastKind = kind
            lastText = text
            return []
        case .reply(let text, let done):
            return take(reply: text, done: done)
        case .spoken:
            speaking = false
            return leaving ? apply(.end) : sayNext()
        case .connection(let isLive, let session):
            defer { live = isLive }
            if isLive {
                currentSession = session
                if held != nil, heldSession != session {
                    held = nil
                    heldSession = nil
                    heard = ""
                }
            } else {
                if let sent = inFlight {
                    uncertainDelivery = sent
                    inFlight = nil
                    waiting = false
                }
                if !Self.isNoise(heard) {
                    held = heard
                    heldSession = currentSession
                }
            }
            if isLive == live { return [] }
            return [.earcon(isLive ? .reconnect : .error)]
        case .sendHeld:
            guard canSendHeld, let text = held else { return [] }
            held = nil
            heldSession = nil
            heard = text
            return finishTurn()
        case .delivered:
            inFlight = nil
            return []
        case .failed:
            waiting = false
            if let sent = inFlight {
                uncertainDelivery = sent
                inFlight = nil
            }
            return [.earcon(.error)] + (micOpen ? [.openMic] : [])
        case .device(let results):
            guard runningDevice else { return [] }
            runningDevice = false
            waiting = true
            return [.sendResults(DeviceProtocol.message(results))]
        }
    }

    private mutating func listen() -> [Action] {
        let was = micOpen
        micOpen = true
        return was ? [] : [.openMic, .earcon(.listen)]
    }

    private mutating func muteMic() -> [Action] {
        micOpen = false
        heard = ""
        return [.closeMic]
    }

    /// Stops the speech; the session works on.
    private mutating func hush() -> [Action] {
        speaking = false
        if pending == nil, !leaving {
            hushed = true
            interrupted = true
        }
        leaving = false
        return [.stopSpeaking]
    }

    /// A tap while speaking: stop the speech and listen.
    private mutating func interrupt() -> [Action] {
        var out = hush()
        if !micOpen {
            micOpen = true
            out += [.openMic, .earcon(.listen)]
        }
        return out
    }

    private mutating func hear(_ text: String, at: TimeInterval) -> [Action] {
        let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard micOpen else { return [] }
        if t != heard && !t.isEmpty { lastWordAt = at }
        heard = t
        if !live, !Self.isNoise(t) {
            if heldSession == nil { heldSession = currentSession }
            held = t
        }
        guard speaking, Self.wordCount(t) - bargeBase >= Self.bargeInWords else { return [] }
        return hush()
    }

    /// Sends what was heard, or answers the pending question with it; "new topic" alone rolls the topic over, "hang up" or "end call" alone ends Voice Mode.
    private mutating func finishTurn() -> [Action] {
        let said = heard
        heard = ""
        guard !said.isEmpty else { return [] }
        if Self.normal(said) == "new topic" { return [.newTopic] }
        if ["hang up", "end call"].contains(Self.normal(said)) {
            micOpen = false
            speaking = true
            leaving = true
            return [.closeMic, .speak("Goodbye.")]
        }
        interrupted = false
        if let q = pending {
            let answer = Self.reply(to: said) ?? said
            waiting = true
            inFlight = answer
            return [.answer(id: q.id, text: answer), .earcon(.send)]
        }
        waiting = true
        inFlight = said
        return [.send(said), .earcon(.send)]
    }

    private mutating func take(_ row: SessionRow) -> [Action] {
        busy = row.state == .busy || row.state == .starting
        streams = row.tool == "claude" || row.tool == "agy"
        let q = row.state.isLive ? (row.latestQuestion ?? row.questions?.last) : nil
        pending = q
        guard let q else {
            announced = nil
            return []
        }
        guard announced != q.id else { return [] }
        announced = q.id
        speaking = true
        bargeBase = Self.wordCount(heard)
        return [.speak(q.question + " Say \"send it\" or \"cancel\".")]
    }

    private mutating func take(reply text: String, done: Bool) -> [Action] {
        if text.isEmpty || !text.hasPrefix(spokenReply ?? "") {
            spokenReply = nil
            sayable = ""
            said = 0
            hushed = false
        }
        let asked = waiting
        // The session's first reply is what was already said before Voice Mode opened.
        let old = !sawReply && !asked
        if done {
            waiting = false
            if asked { inFlight = nil }
            sawReply = true
            let before = spokenReply ?? ""
            guard text != before else { return [] }
            spokenReply = text
            sayable = text
            let requests = old ? [] : DeviceProtocol.requests(in: String(text.dropFirst(before.count)))
            if !requests.isEmpty {
                said = Self.sentencesSaid(text).count
                runningDevice = true
                return [.device(requests)]
            }
        } else {
            sayable = streams ? text.components(separatedBy: "```" + DeviceProtocol.requestFence)[0] : ""
        }
        if old { said = Self.sentencesSaid(sayable).count }
        return sayNext()
    }

    /// Says the sentences of the reply not said yet, once the speech before them has finished.
    private mutating func sayNext() -> [Action] {
        guard !speaking, !hushed else { return [] }
        let all = Self.sentencesSaid(sayable)
        guard all.count > said else { return [] }
        let say = all.dropFirst(said).joined(separator: " ")
        said = all.count
        speaking = true
        bargeBase = Self.wordCount(heard)
        return [.speak(say)]
    }

    /// A growing text up to the end of its last whole sentence or line.
    static func whole(_ text: String) -> String {
        let c = Array(text)
        let end = c.indices.last { c[$0].isNewline || ($0 > 0 && c[$0].isWhitespace && ".!?".contains(c[$0 - 1])) }
        return end.map { String(c[...$0]) } ?? ""
    }

    /// The words of a reply as they are said aloud: Markdown marks (`* _ \` #`) are dropped, and a sentence with a URL,
    /// a fenced code block or a table line is replaced, once, by a pointer to the screen.
    public static func spoken(_ reply: String) -> String { sentencesSaid(reply).joined(separator: " ") }

    private static func sentencesSaid(_ reply: String) -> [String] {
        let marker = "\u{1}"
        var lines: [String] = []
        var fenced = false
        for raw in reply.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = String(raw)
            let isFence = line.trimmingCharacters(in: .whitespaces).hasPrefix("```")
            if isFence {
                fenced.toggle()
                if lines.last != marker { lines.append(marker) }
            } else if fenced || line.contains("|") {
                if lines.last != marker { lines.append(marker) }
            } else {
                lines.append(line)
            }
        }
        var out: [String] = []
        var pointed = false
        for sentence in sentences(lines) {
            if sentence.contains(marker) || hasURL(sentence) {
                if !pointed { out.append(onScreen) }
                pointed = true
                continue
            }
            let plain = sentence.filter { !"*_`#".contains($0) }.trimmingCharacters(in: .whitespacesAndNewlines)
            if !plain.isEmpty { out.append(plain) }
        }
        return out
    }

    /// Splits at `.`, `!` or `?` that ends a word, and at line ends.
    private static func sentences(_ lines: [String]) -> [String] {
        var out: [String] = []
        for line in lines {
            var cur = ""
            let chars = Array(line)
            for (i, c) in chars.enumerated() {
                cur.append(c)
                if ".!?".contains(c), i + 1 == chars.count || chars[i + 1].isWhitespace {
                    out.append(cur)
                    cur = ""
                }
            }
            if !cur.trimmingCharacters(in: .whitespaces).isEmpty { out.append(cur) }
        }
        return out
    }

    private static func hasURL(_ s: String) -> Bool {
        let l = s.lowercased()
        return l.contains("http://") || l.contains("https://") || l.contains("www.")
    }

    private static func wordCount(_ s: String) -> Int {
        s.split(whereSeparator: \.isWhitespace).count
    }

    /// No letter or digit, one letter repeated, or only fillers. A lone letter and a number are kept: they can answer a question.
    private static func isNoise(_ said: String) -> Bool {
        let words = normal(said).split(separator: " ")
        let chars = words.joined()
        return words.allSatisfy { $0 == "um" || $0 == "uh" } || (chars.count > 1 && Set(chars).count == 1 && chars.allSatisfy(\.isLetter))
    }

    private static func silence(after said: String) -> TimeInterval {
        let last = normal(said).split(separator: " ").last.map(String.init) ?? ""
        return trailingWords.contains(last) ? trailingSilence : silence
    }

    private static func normal(_ s: String) -> String {
        s.lowercased().filter { $0.isLetter || $0.isNumber || $0 == " " }
            .split(separator: " ").joined(separator: " ")
    }

    /// `Yes, go ahead.` or `No, cancel that.` for a whole utterance that confirms or cancels; nil for anything else.
    static func reply(to said: String) -> String? {
        switch normal(said) {
        case "send it", "yes", "confirm", "go ahead": return confirmText
        case "cancel", "no", "stop": return cancelText
        default: return nil
        }
    }
}

/// The wire side of Voice Mode on the chief node `local`: which project, its session, and what the session says.
public actor VoiceSession {
    private let api: OperatorAPI
    private let override: String?

    /// `override` nil or empty is Chief's choice.
    public init(api: OperatorAPI, override: String?) {
        self.api = api
        self.override = override?.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// The override if set, else the `nodes` answer's top-level `assistant_project` when it is a non-empty string.
    public func target() async throws -> String? {
        if let o = override, !o.isEmpty { return o }
        let v = try await api.client.call("nodes", params: .object([:]))
        guard let p = v["assistant_project"]?.stringValue?.trimmingCharacters(in: .whitespacesAndNewlines), !p.isEmpty else { return nil }
        return p
    }

    /// The chief's own session, which Voice Mode talks to when no project is chosen or advertised.
    public static let chief = SessionRef(node: "local", name: "chief")

    /// The target project's live chat session (`open`), else the chief.
    public func resolve() async throws -> SessionRef {
        guard let project = try await target() else { return Self.chief }
        return try await open(project)
    }

    /// The first live chat session of the project on `local`, else a new one.
    public func open(_ project: String) async throws -> SessionRef {
        let rows = try await api.ps(node: "local")
        if let r = rows.first(where: { $0.project == project && $0.state.isLive && !$0.isTerminal }) {
            return SessionRef(node: "local", name: r.name)
        }
        return SessionRef(node: "local", name: try await api.start(project: project, node: "local").name)
    }

    /// The session now, then at each change: its row, its latest entry and its reply since the last message.
    public func follow(_ ref: SessionRef) -> AsyncThrowingStream<VoiceTurn.Input, Error> {
        let api = self.api
        return AsyncThrowingStream { k in
            let task = Task {
                var last = Last()
                do {
                    try await Self.read(api, ref, &last, k)
                    for try await change in await api.changes(node: ref.node) {
                        switch change {
                        case .sync, .status: try await Self.read(api, ref, &last, k)
                        case .transcript(let name) where name == last.row?.name: try await Self.read(api, ref, &last, k)
                        default: break
                        }
                    }
                    k.finish()
                } catch {
                    k.finish(throwing: error)
                }
            }
            k.onTermination = { _ in task.cancel() }
        }
    }

    private struct Last {
        var row: SessionRow?
        var entry: [String]?
        var reply: [String]?
    }

    private static func read(_ api: OperatorAPI, _ ref: SessionRef, _ last: inout Last,
                             _ k: AsyncThrowingStream<VoiceTurn.Input, Error>.Continuation) async throws {
        let rows = try await api.ps(node: ref.node)
        // As the node resolves the alias: a session named `chief` first, else the live chief that leads no topic.
        guard let row = rows.first(where: { $0.name == ref.name }) ?? rows.first(where: {
            ref.name == chief.name && $0.role == "chief" && ($0.leadOf ?? "").isEmpty && $0.state.isLive
        }) else {
            throw WireError(code: "not_found", message: "no session \(ref)")
        }
        let page = try await api.transcript(ref, limit: 200)
        let entries = page.entries.filter { $0.parent == nil }
        if row != last.row {
            last.row = row
            k.yield(.row(row))
        }
        if let e = entries.last {
            let now = [e.kind, e.text ?? ""]
            if now != last.entry {
                last.entry = now
                k.yield(.entry(kind: e.kind, text: e.text ?? ""))
            }
        }
        let since = entries.lastIndex { $0.kind == "user" }.map { entries.index(after: $0) } ?? entries.startIndex
        let texts = entries[since...].filter { $0.kind == "assistant" }.compactMap(\.text) + [VoiceTurn.whole(page.streaming ?? "")]
        let text = texts.filter { !$0.isEmpty }.joined(separator: "\n")
        let done = !(row.state == .busy || row.state == .starting)
        let reply = [text, done ? "1" : "0"]
        if reply != last.reply {
            last.reply = reply
            k.yield(.reply(text, done: done))
        }
    }
}

/// One request the assistant asks the phone to run, from a fenced `op-device` block in its reply.
public struct DeviceRequest: Sendable, Equatable {
    public let id: String
    public let op: String
    public let args: [String: JSONValue]

    public init(id: String, op: String, args: [String: JSONValue]) {
        self.id = id
        self.op = op
        self.args = args
    }
}

/// The answer to one `DeviceRequest`: `result` when `ok`, else a one-line `error`.
public struct DeviceResult: Sendable, Equatable {
    public let id: String
    public let ok: Bool
    public let result: JSONValue?
    public let error: String?

    public init(id: String, ok: Bool, result: JSONValue? = nil, error: String? = nil) {
        self.id = id
        self.ok = ok
        self.result = result
        self.error = error
    }
}

/// The chat-text protocol between the assistant and the phone's Calendar, Reminders and Contacts (apps/native/README.md).
public enum DeviceProtocol {
    public static let requestFence = "op-device"
    public static let resultFence = "op-device-result"

    /// Every fenced `op-device` block in a reply, in order; a block that is not a JSON object is a request with an empty id and op.
    public static func requests(in reply: String) -> [DeviceRequest] {
        var out: [DeviceRequest] = []
        var body: [String]?
        for raw in reply.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = raw.trimmingCharacters(in: .whitespaces)
            if var lines = body {
                if line.hasPrefix("```") {
                    out.append(request(lines.joined(separator: "\n")))
                    body = nil
                } else {
                    lines.append(String(raw))
                    body = lines
                }
            } else if line == "```" + requestFence {
                body = []
            }
        }
        return out
    }

    /// One user message holding an `op-device-result` block per result.
    public static func message(_ results: [DeviceResult]) -> String {
        results.map { r in
            var o: [String: JSONValue] = ["id": .string(r.id), "ok": .bool(r.ok)]
            if r.ok { o["result"] = r.result ?? .null } else { o["error"] = .string(r.error ?? "failed") }
            let json = (try? JSONEncoder.op.encode(JSONValue.object(o))).flatMap { String(data: $0, encoding: .utf8) } ?? "{}"
            return "```\(resultFence)\n\(json)\n```"
        }.joined(separator: "\n")
    }

    private static func request(_ text: String) -> DeviceRequest {
        guard let data = text.data(using: .utf8),
              let v = try? JSONDecoder.op.decode(JSONValue.self, from: data),
              let o = v.objectValue,
              let id = o["id"]?.stringValue,
              let op = o["op"]?.stringValue else {
            return DeviceRequest(id: "", op: "", args: [:])
        }
        return DeviceRequest(id: id, op: op, args: o)
    }
}
