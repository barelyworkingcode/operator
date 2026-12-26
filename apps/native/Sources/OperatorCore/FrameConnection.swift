import Foundation

/// One open socket to a page: text frames out, text frames in. The seam where transports plug in:
/// `WebSocketConnection` speaks to a real page, `MockConnection` to the in-process `MockPage`.
public protocol FrameConnection: AnyObject, Sendable {
    /// Frames from the page, in order. Finishes when the socket closes, throwing when it failed.
    var incoming: AsyncThrowingStream<String, Error> { get }
    func send(_ text: String) async throws
    func close()
}

/// Makes a fresh connection; the client calls it again after a drop.
public protocol FrameConnector: Sendable {
    func connect() async throws -> FrameConnection
    /// A label for the UI: "mock", "op-mac.example.ts.net".
    var label: String { get }
}
