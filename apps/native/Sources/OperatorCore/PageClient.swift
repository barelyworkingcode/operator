import Foundation

/// One item of a stream request.
public enum StreamItem: Sendable, Equatable {
    case event(JSONValue)
    case data(Data)
}

/// Multiplexes requests over one `FrameConnection`: ids, answers, streams and terminal byte streams.
/// It holds no session state; `OperatorAPI` gives it types and `MeshStore` gives it a model.
public actor PageClient {
    private enum Pending {
        case call(CheckedContinuation<JSONValue, Error>)
        case stream(AsyncThrowingStream<StreamItem, Error>.Continuation, result: StreamResultBox)
    }

    private let connection: FrameConnection
    private var pending: [String: Pending] = [:]
    private var nextID = 0
    private var reader: Task<Void, Never>?
    private var closed = false
    private let onClose: @Sendable (Error?) -> Void

    public init(connection: FrameConnection, onClose: @escaping @Sendable (Error?) -> Void = { _ in }) {
        self.connection = connection
        self.onClose = onClose
    }

    /// Starts reading frames. Call once.
    public func start() {
        guard reader == nil else { return }
        let incoming = connection.incoming
        reader = Task { [weak self] in
            do {
                for try await text in incoming {
                    await self?.dispatch(text)
                }
                await self?.shutdown(ClientError.connectionLost)
            } catch {
                await self?.shutdown(error)
            }
        }
    }

    public func close() {
        connection.close()
        shutdown(nil)
    }

    public var isClosed: Bool { closed }

    // MARK: requests

    /// A request with one answer. A failure also goes to the trail a report carries.
    public func call(_ method: String, node: String = "local", params: JSONValue? = nil) async throws -> JSONValue {
        do {
            guard !closed else { throw ClientError.notConnected }
            let id = mintID()
            let frame = OutFrame.request(id: id, node: node, method: method, params: params, trace: Trace.mint())
            return try await withCheckedThrowingContinuation { (k: CheckedContinuation<JSONValue, Error>) in
                pending[id] = .call(k)
                Task { await self.write(frame) }
            }
        } catch {
            Trail.shared.add("error", (error as? WireError).map { "\($0.code) \($0.message)" } ?? "\(method) \(error.localizedDescription)")
            throw error
        }
    }

    /// Counts one opened screen on the node. Nothing waits for the answer, and a failure is dropped.
    func countScreen(_ word: String) async {
        guard !closed else { return }
        let params = JSONValue.object(["client": .string("ios"), "name": .string("screen." + word)])
        await write(.request(id: mintID(), node: "local", method: "count", params: params, trace: nil))
    }

    /// A stream request: events or bytes, then the end. Cancelling the consumer sends `end`.
    /// `result` holds the final `result` of the stream once it has finished, if there was one.
    public func stream(_ method: String, node: String = "local", params: JSONValue? = nil) -> OpenStream {
        let id = mintID()
        let box = StreamResultBox()
        let (s, k) = AsyncThrowingStream<StreamItem, Error>.makeStream(bufferingPolicy: .unbounded)
        if closed {
            k.finish(throwing: ClientError.notConnected)
            return OpenStream(id: id, items: s, result: box, client: self)
        }
        pending[id] = .stream(k, result: box)
        k.onTermination = { [weak self] why in
            if case .cancelled = why { Task { await self?.endStream(id) } }
        }
        let frame = OutFrame.request(id: id, node: node, method: method, params: params, trace: Trace.mint())
        Task { await self.write(frame) }
        return OpenStream(id: id, items: s, result: box, client: self)
    }

    /// Sends bytes or a control on an open byte stream (a terminal).
    public func sendOnStream(_ frame: OutFrame) async {
        guard pending[frame.id] != nil else { return }
        await write(frame)
    }

    public func endStream(_ id: String) async {
        guard let p = pending.removeValue(forKey: id) else { return }
        if case .stream(let k, _) = p { k.finish() }
        await write(.end(id: id))
    }

    // MARK: internals

    private func mintID() -> String {
        nextID += 1
        return "n\(nextID)"
    }

    private func write(_ frame: OutFrame) async {
        do {
            try await connection.send(try frame.encoded())
        } catch {
            fail(frame.id, error)
        }
    }

    private func fail(_ id: String, _ error: Error) {
        guard let p = pending.removeValue(forKey: id) else { return }
        switch p {
        case .call(let k): k.resume(throwing: error)
        case .stream(let k, _): k.finish(throwing: error)
        }
    }

    func dispatch(_ text: String) {
        guard let frame = try? InFrame.decode(text), let p = pending[frame.id] else { return }
        switch (p, frame) {
        case (.call(let k), .result(_, let v)):
            pending[frame.id] = nil
            k.resume(returning: v)
        case (.call(let k), .error(_, let e)):
            pending[frame.id] = nil
            k.resume(throwing: e)
        case (.call(let k), .end):
            pending[frame.id] = nil
            k.resume(throwing: ClientError.unexpectedEnd(method: frame.id))
        case (.call, .event), (.call, .data):
            break // a call that streams (a chief's ask) drops its events, as the node's Call does
        case (.stream(let k, _), .event(_, let v)):
            k.yield(.event(v))
        case (.stream(let k, _), .data(_, let d)):
            k.yield(.data(d))
        case (.stream(let k, let box), .result(_, let v)):
            pending[frame.id] = nil
            box.set(v)
            k.finish()
        case (.stream(let k, _), .error(_, let e)):
            pending[frame.id] = nil
            k.finish(throwing: e)
        case (.stream(let k, _), .end):
            pending[frame.id] = nil
            k.finish()
        }
    }

    private func shutdown(_ error: Error?) {
        guard !closed else { return }
        closed = true
        let all = pending
        pending = [:]
        for (_, p) in all {
            switch p {
            case .call(let k): k.resume(throwing: error ?? ClientError.connectionLost)
            case .stream(let k, _): k.finish(throwing: error ?? ClientError.connectionLost)
            }
        }
        onClose(error)
    }
}

/// An open stream request.
public struct OpenStream: Sendable {
    public let id: String
    public let items: AsyncThrowingStream<StreamItem, Error>
    public let result: StreamResultBox
    let client: PageClient

    public func send(_ bytes: Data) async {
        // The page and node take at most 64 KiB raw per data frame.
        var i = bytes.startIndex
        while i < bytes.endIndex {
            let j = bytes.index(i, offsetBy: 65536, limitedBy: bytes.endIndex) ?? bytes.endIndex
            await client.sendOnStream(.data(id: id, bytes: bytes.subdata(in: i..<j)))
            i = j
        }
    }

    public func control(_ c: TerminalControl) async {
        await client.sendOnStream(.control(id: id, control: c))
    }

    public func end() async {
        await client.endStream(id)
    }
}

public final class StreamResultBox: @unchecked Sendable {
    private let lock = NSLock()
    private var value: JSONValue?

    func set(_ v: JSONValue) {
        lock.lock()
        value = v
        lock.unlock()
    }

    public var result: JSONValue? {
        lock.lock()
        defer { lock.unlock() }
        return value
    }
}

enum Trace {
    /// 16 lowercase hex characters, as the page sends per action.
    static func mint() -> String {
        var g = SystemRandomNumberGenerator()
        return String(format: "%016llx", g.next() as UInt64)
    }
}
