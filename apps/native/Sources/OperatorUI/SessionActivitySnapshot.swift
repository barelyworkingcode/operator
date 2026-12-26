import Foundation
import OperatorCore

/// Pure Foundation snapshot for the busy-session Live Activity (Lock Screen and Dynamic Island).
/// Shared between `LiveSession` (iOS) and Linux-runnable unit tests.
public struct SessionActivitySnapshot: Codable, Hashable, Sendable {
    public static let maxDetailLength = 120

    public var state: String
    public var stateLabel: String
    public var detail: String
    public var link: String
    public var isLive: Bool

    public init(state: String, stateLabel: String, detail: String, link: String, isLive: Bool) {
        self.state = state
        self.stateLabel = stateLabel
        self.detail = detail
        self.link = link
        self.isLive = isLive
    }

    public static func from(ref: SessionRef, row: SessionRow) -> SessionActivitySnapshot {
        let state = row.state
        let rawDetail: String
        if let q = row.latestQuestion, !q.question.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            rawDetail = "Asks you: \(q.question)"
        } else if let line = row.lastLine?.trimmingCharacters(in: .whitespacesAndNewlines), !line.isEmpty {
            rawDetail = line
        } else if let title = row.title?.trimmingCharacters(in: .whitespacesAndNewlines), !title.isEmpty {
            rawDetail = title
        } else {
            rawDetail = state.isLive ? "Waiting for activity" : "Session ended"
        }

        let singleLine = rawDetail
            .replacingOccurrences(of: "\r\n", with: " ")
            .replacingOccurrences(of: "\n", with: " ")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        let detail: String
        if singleLine.count > maxDetailLength {
            detail = String(singleLine.prefix(maxDetailLength - 1)) + "…"
        } else {
            detail = singleLine
        }

        let label: String
        switch state {
        case .needsYou: label = "needs you"
        case .stalled: label = "stalled"
        case .busy, .starting: label = "busy"
        case .idle: label = "idle"
        case .running, .attached: label = "running"
        case .exited, .dead: label = "ended"
        case .other(let s): label = s
        }

        return SessionActivitySnapshot(
            state: state.raw,
            stateLabel: label,
            detail: detail,
            link: "opapp://s/\(ref.description)",
            isLive: state.isLive
        )
    }

    /// Footer note under the session Live Activity (D6: updates only while the app is open).
    public static func footer(node: String, mesh: String, stale: Bool) -> String {
        stale ? "\(node) · open Operator to refresh" : "\(node) · \(mesh)"
    }

    /// SF Symbol name for a session state raw string.
    public static func symbolName(for stateRaw: String) -> String {
        switch stateRaw {
        case "needs-you": return "questionmark.bubble.fill"
        case "stalled": return "exclamationmark.triangle.fill"
        case "busy", "starting": return "bolt.fill"
        case "idle": return "checkmark.circle.fill"
        case "running", "attached": return "terminal.fill"
        default: return "stop.circle.fill"
        }
    }
}
