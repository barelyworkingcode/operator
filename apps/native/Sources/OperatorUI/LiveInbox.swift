#if os(iOS) && canImport(ActivityKit)
import ActivityKit
import Foundation
import OperatorActivity
import OperatorCore
import os

/// The inbox as a Live Activity (lock screen, Dynamic Island). Without push (D6) only the open app updates it, so
/// it goes stale an hour after the last change and ends when the inbox empties or the app forgets the mesh.
@MainActor
final class LiveInbox {
    static let shared = LiveInbox()
    private let log = Logger(subsystem: "com.barelyworkingcode.operator", category: "liveactivity")
    private var activity: Activity<InboxActivityAttributes>?
    private var last: InboxActivityAttributes.ContentState?

    private init() {
        activity = Activity<InboxActivityAttributes>.activities.first // one left by a previous run
    }

    func update(_ inbox: [InboxItem], mesh: String) {
        guard let state = Self.state(inbox) else { return end() }
        guard ActivityAuthorizationInfo().areActivitiesEnabled else { return }
        if let a = activity, a.attributes.mesh != mesh { end(); return update(inbox, mesh: mesh) }
        guard state != last else { return }
        last = state
        let content = ActivityContent(state: state, staleDate: Date().addingTimeInterval(3600))
        if let a = activity {
            Task { await a.update(content) }
        } else {
            do {
                activity = try Activity.request(attributes: InboxActivityAttributes(mesh: mesh), content: content)
            } catch {
                log.error("request: \(error.localizedDescription, privacy: .public)")
            }
        }
    }

    /// Ends every inbox activity, not only the one held: earlier runs can leave more than one.
    func end() {
        last = nil
        activity = nil
        for a in Activity<InboxActivityAttributes>.activities {
            Task { await a.end(nil, dismissalPolicy: .immediate) }
        }
    }

    /// The count and the oldest item, which is the one waiting longest.
    static func state(_ inbox: [InboxItem]) -> InboxActivityAttributes.ContentState? {
        guard let top = inbox.min(by: { $0.askedAt < $1.askedAt }) else { return nil }
        switch top {
        case .question(let ref, let row, let q):
            return .init(count: inbox.count, topTitle: row.name, topText: q.question, topLink: "opapp://s/\(ref.description)")
        case .ask(let node, let a):
            return .init(count: inbox.count, topTitle: "Owner ask · \(node)",
                         topText: a.effect ?? a.command ?? a.method ?? "", topLink: nil)
        }
    }
}
#endif
