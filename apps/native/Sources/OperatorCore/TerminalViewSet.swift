import Foundation

/// The sessions whose Terminal view is on, kept as `<node>/<name>` ids, as the page's op-page-term does.
public struct TerminalViewSet: Equatable, Sendable {
    public private(set) var ids: Set<String>
    private var seen: Set<String> = []

    public init(ids: Set<String> = []) { self.ids = ids }

    static func id(_ ref: SessionRef) -> String { "\(ref.node)/\(ref.name)" }

    public func contains(_ ref: SessionRef) -> Bool { ids.contains(Self.id(ref)) }

    public mutating func set(_ ref: SessionRef, on: Bool) {
        if on { ids.insert(Self.id(ref)) } else { ids.remove(Self.id(ref)) }
    }

    /// Settles the view against the session: on the first time it is seen past starting and is attached and ready
    /// (a TUI ready for its terminal), so a later switch back to Chat holds; off once it has ended or its node is
    /// unreachable. Returns whether the set changed.
    @discardableResult
    public mutating func reconcile(_ ref: SessionRef, row: SessionRow?, nodeOnline: Bool) -> Bool {
        let before = ids
        if let row, !row.isTerminal {
            if row.state != .starting, seen.insert(Self.id(ref)).inserted,
               row.state == .attached, row.reason == "ready", nodeOnline { set(ref, on: true) }
            if !row.state.isLive || !nodeOnline { set(ref, on: false) }
        }
        return ids != before
    }

    /// Why the Chat | Terminal toggle is off, or nil when it works.
    public static func disabledReason(row: SessionRow, nodeOnline: Bool) -> String? {
        if !row.state.isLive { return "The session has ended" }
        if !nodeOnline { return "The node is offline" }
        return nil
    }

    static let key = "terminalViews"

    public static func load(_ d: UserDefaults = .standard) -> TerminalViewSet {
        TerminalViewSet(ids: Set(d.stringArray(forKey: key) ?? []))
    }

    public func save(_ d: UserDefaults = .standard) { d.set(ids.sorted(), forKey: Self.key) }
}
