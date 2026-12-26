import Foundation
import Observation

/// The Mac's multi-pane workspace: which sessions are open side by side, which one has focus, and how the space is split.
/// A new pane starts pinned, so `open` adds a pane beside it; an unpinned pane is the one `open` replaces.
@MainActor
@Observable
public final class WorkspaceState {
    public struct Pane: Identifiable, Equatable, Sendable {
        public let id: UUID
        public var sessionID: SessionRef
        public var pinned: Bool

        public init(id: UUID = UUID(), sessionID: SessionRef, pinned: Bool = false) {
            self.id = id
            self.sessionID = sessionID
            self.pinned = pinned
        }
    }

    public static let ratioRange: ClosedRange<Double> = 0.2...0.8

    public private(set) var panes: [Pane] = []
    public private(set) var focusedPaneID: UUID?
    public private(set) var zoomedPaneID: UUID?
    /// The share of the width given to the first column (two panes side by side, or the grid's left column).
    public private(set) var columnRatio: Double = 0.5
    /// The share of the height given to the top pane of the grid's left and right columns.
    public private(set) var rowRatios: [Double] = [0.5, 0.5]

    public init() {}

    public var focusedPane: Pane? { panes.first { $0.id == focusedPaneID } }
    public var zoomedPane: Pane? { panes.first { $0.id == zoomedPaneID } }

    public func pane(_ id: UUID) -> Pane? { panes.first { $0.id == id } }

    /// Shows `sessionID`: focuses its pane if one is open, else takes over the focused pane unless it is pinned,
    /// else adds a pane.
    public func open(_ sessionID: SessionRef) {
        if focusExisting(sessionID) { return }
        if let i = panes.firstIndex(where: { $0.id == focusedPaneID }), !panes[i].pinned {
            panes[i].sessionID = sessionID
            return
        }
        append(sessionID)
    }

    public func openInNewPane(_ sessionID: SessionRef) {
        if focusExisting(sessionID) { return }
        append(sessionID)
    }

    public func focus(_ paneID: UUID) {
        guard pane(paneID) != nil else { return }
        focusedPaneID = paneID
    }

    public func close(_ paneID: UUID) {
        guard let i = panes.firstIndex(where: { $0.id == paneID }) else { return }
        panes.remove(at: i)
        if zoomedPaneID == paneID { zoomedPaneID = nil }
        if focusedPaneID == paneID {
            focusedPaneID = panes.isEmpty ? nil : panes[min(i, panes.count - 1)].id
        }
    }

    public func togglePin(_ paneID: UUID) {
        guard let i = panes.firstIndex(where: { $0.id == paneID }) else { return }
        panes[i].pinned.toggle()
    }

    public func toggleZoom(_ paneID: UUID) {
        guard pane(paneID) != nil else { return }
        if zoomedPaneID == paneID {
            zoomedPaneID = nil
        } else {
            zoomedPaneID = paneID
            focusedPaneID = paneID
        }
    }

    public func unzoom() { zoomedPaneID = nil }

    public func setColumnRatio(_ r: Double) { columnRatio = Self.clamp(r) }

    public func setRowRatio(_ r: Double, column: Int) {
        guard rowRatios.indices.contains(column) else { return }
        rowRatios[column] = Self.clamp(r)
    }

    public func focusNext() { step(1) }
    public func focusPrevious() { step(-1) }

    /// Drag-reorder: puts the pane at `toIndex` (clamped) among the panes.
    public func move(paneID: UUID, toIndex: Int) {
        guard let from = panes.firstIndex(where: { $0.id == paneID }) else { return }
        let p = panes.remove(at: from)
        panes.insert(p, at: min(max(toIndex, 0), panes.count))
    }

    private func focusExisting(_ sessionID: SessionRef) -> Bool {
        guard let p = panes.first(where: { $0.sessionID == sessionID }) else { return false }
        focusedPaneID = p.id
        if zoomedPaneID != nil && zoomedPaneID != p.id { zoomedPaneID = p.id }
        return true
    }

    private func append(_ sessionID: SessionRef) {
        let p = Pane(sessionID: sessionID, pinned: true)
        panes.append(p)
        focusedPaneID = p.id
        if zoomedPaneID != nil { zoomedPaneID = p.id }
    }

    private func step(_ by: Int) {
        guard !panes.isEmpty else { return }
        let cur = panes.firstIndex { $0.id == focusedPaneID } ?? (by > 0 ? -1 : 0)
        let next = panes[((cur + by) % panes.count + panes.count) % panes.count].id
        focusedPaneID = next
        if zoomedPaneID != nil { zoomedPaneID = next }
    }

    private static func clamp(_ r: Double) -> Double { min(max(r, ratioRange.lowerBound), ratioRange.upperBound) }
}
