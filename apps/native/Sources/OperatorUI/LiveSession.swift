#if os(iOS) && canImport(ActivityKit)
import ActivityKit
import Foundation
import Observation
import OperatorActivity
import OperatorCore
import os

/// Follows one pinned session in a Lock Screen / Dynamic Island Live Activity (DESIGN §5.3).
/// Without push (D6) only the open app updates it, so it goes stale an hour after the last update.
@MainActor
@Observable
final class LiveSession {
    static let shared = LiveSession()
    private let log = Logger(subsystem: "com.barelyworkingcode.operator", category: "liveactivity")
    public private(set) var pinned: SessionRef?
    @ObservationIgnored private var activity: Activity<SessionActivityAttributes>?
    @ObservationIgnored private var last: SessionActivityAttributes.ContentState?

    private init() {
        if let existing = Activity<SessionActivityAttributes>.activities.first {
            activity = existing
            pinned = SessionRef(node: existing.attributes.node, name: existing.attributes.sessionName)
            last = existing.content.state
        }
    }

    func isPinned(_ ref: SessionRef) -> Bool {
        pinned == ref
    }

    func toggle(_ ref: SessionRef, row: SessionRow, mesh: String) {
        if isPinned(ref) {
            unpin()
        } else {
            pin(ref, row: row, mesh: mesh)
        }
    }

    func pin(_ ref: SessionRef, row: SessionRow, mesh: String) {
        guard ActivityAuthorizationInfo().areActivitiesEnabled else { return }
        if pinned != nil { unpin() }
        let snap = SessionActivitySnapshot.from(ref: ref, row: row)
        let state = SessionActivityAttributes.ContentState(
            state: snap.state,
            stateLabel: snap.stateLabel,
            detail: snap.detail,
            isLive: snap.isLive
        )
        let attrs = SessionActivityAttributes(
            sessionName: ref.name,
            node: ref.node,
            mesh: mesh,
            link: snap.link,
            role: SessionRole(role: row.role, leadOf: row.leadOf, topic: row.topic).rawValue
        )
        let content = ActivityContent(state: state, staleDate: Date().addingTimeInterval(3600))
        do {
            activity = try Activity.request(attributes: attrs, content: content)
            pinned = ref
            last = state
        } catch {
            log.error("session activity request: \(error.localizedDescription, privacy: .public)")
        }
    }

    func sync(sessions: [String: [SessionRow]], mesh: String) {
        guard let ref = pinned, let a = activity else { return }
        if a.attributes.mesh != mesh {
            unpin()
            return
        }
        guard let row = sessions[ref.node]?.first(where: { $0.name == ref.name }) else { return }
        let snap = SessionActivitySnapshot.from(ref: ref, row: row)
        let state = SessionActivityAttributes.ContentState(
            state: snap.state,
            stateLabel: snap.stateLabel,
            detail: snap.detail,
            isLive: snap.isLive
        )
        guard state != last else { return }
        last = state
        let content = ActivityContent(state: state, staleDate: Date().addingTimeInterval(3600))
        Task { await a.update(content) }
    }

    func unpin() {
        pinned = nil
        last = nil
        guard let a = activity else { return }
        activity = nil
        Task { await a.end(nil, dismissalPolicy: .immediate) }
    }
}
#endif
