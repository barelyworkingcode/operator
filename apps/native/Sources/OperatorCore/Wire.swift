import Foundation

/// The page's `/ws` frames (docs/CLI.md, `op page`). One JSON object per WebSocket text frame.
///
/// Client to page:
///   request          {"id", "node", "method", "params", "trace"}
///   terminal bytes   {"id", "type": "data", "data": "<base64>"}
///   terminal control {"id", "type": "control", "control": {"kind", ...}}
///   end of a stream  {"id", "type": "end"}
///
/// Page to client:
///   {"id", "result"} | {"id", "error": {"code", "message", "hint"}} | {"id", "event"} | {"id", "data"} | {"id", "end": true}
public enum OutFrame: Sendable, Equatable {
    case request(id: String, node: String, method: String, params: JSONValue?, trace: String?)
    case data(id: String, bytes: Data)
    case control(id: String, control: TerminalControl)
    case end(id: String)

    public var id: String {
        switch self {
        case .request(let id, _, _, _, _), .data(let id, _), .control(let id, _), .end(let id): return id
        }
    }

    public func encoded() throws -> String {
        var o: [String: JSONValue] = ["id": .string(id)]
        switch self {
        case .request(_, let node, let method, let params, let trace):
            o["node"] = .string(node)
            o["method"] = .string(method)
            if let params { o["params"] = params }
            if let trace { o["trace"] = .string(trace) }
        case .data(_, let bytes):
            o["type"] = .string("data")
            o["data"] = .string(bytes.base64EncodedString())
        case .control(_, let control):
            o["type"] = .string("control")
            o["control"] = control.json
        case .end:
            o["type"] = .string("end")
        }
        return String(decoding: try JSONEncoder.op.encode(JSONValue.object(o)), as: UTF8.self)
    }
}

/// The controls the page relays on a terminal stream (`terminal_controls` in docs/app-api.json).
public enum TerminalControl: Sendable, Equatable {
    case take, release, detach, unsize
    case resize(cols: Int, rows: Int)

    public static let allKinds = ["detach", "release", "resize", "take", "unsize"]

    var json: JSONValue {
        switch self {
        case .take: return .object(["kind": .string("take")])
        case .release: return .object(["kind": .string("release")])
        case .detach: return .object(["kind": .string("detach")])
        case .unsize: return .object(["kind": .string("unsize")])
        case .resize(let c, let r):
            return .object(["kind": .string("resize"), "cols": .int(Int64(c)), "rows": .int(Int64(r))])
        }
    }
}

public struct WireError: Error, Sendable, Equatable, Codable {
    public var code: String
    public var message: String
    public var hint: String?

    public init(code: String, message: String, hint: String? = nil) {
        self.code = code
        self.message = message
        self.hint = hint
    }
}

extension WireError: LocalizedError {
    public var errorDescription: String? { hint.map { "\(message) (\($0))" } ?? message }
}

public enum InFrame: Sendable, Equatable {
    case result(id: String, JSONValue)
    case error(id: String, WireError)
    case event(id: String, JSONValue)
    case data(id: String, Data)
    case end(id: String)

    public var id: String {
        switch self {
        case .result(let id, _), .error(let id, _), .event(let id, _), .data(let id, _), .end(let id): return id
        }
    }

    public static func decode(_ text: String) throws -> InFrame {
        let v = try JSONDecoder.op.decode(JSONValue.self, from: Data(text.utf8))
        guard case .object(let o) = v else { throw ClientError.badFrame(text) }
        let id: String
        switch o["id"] {
        case .string(let s): id = s
        case .int(let i): id = String(i)
        default: id = ""
        }
        if let e = o["error"] { return .error(id: id, try e.decode(WireError.self)) }
        if let r = o["result"] { return .result(id: id, r) }
        if let ev = o["event"] { return .event(id: id, ev) }
        if case .string(let b64)? = o["data"] {
            guard let d = Data(base64Encoded: b64) else { throw ClientError.badFrame(text) }
            return .data(id: id, d)
        }
        if o["end"]?.boolValue == true { return .end(id: id) }
        throw ClientError.badFrame(text)
    }
}

public enum ClientError: Error, Sendable, Equatable, LocalizedError {
    case badFrame(String)
    case connectionLost
    case notConnected
    case timedOut(method: String)
    case unexpectedEnd(method: String)
    case signIn(String)
    /// The page refused the upgrade (HTTP 401): device not admitted on the tailnet, or a stale dev cookie. Retrying does not help.
    case unauthorized

    public var errorDescription: String? {
        switch self {
        case .badFrame: return "the page sent a frame the app cannot read"
        case .connectionLost: return "connection lost"
        case .notConnected: return "not connected"
        case .timedOut(let m): return "no answer to \(m)"
        case .unexpectedEnd(let m): return "\(m) ended with no result"
        case .signIn(let s): return s
        case .unauthorized: return "the page refused this device; check your tailnet connection or sign in again"
        }
    }
}
