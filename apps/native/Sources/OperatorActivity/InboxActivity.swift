#if os(iOS) && canImport(ActivityKit)
import ActivityKit
import Foundation

/// The Live Activity and Dynamic Island of DESIGN §3.2: how many questions and asks wait, and the oldest.
/// With no push (D6) the app updates it only while it is open; it goes stale an hour after the last update.
public struct InboxActivityAttributes: ActivityAttributes {
    public struct ContentState: Codable, Hashable, Sendable {
        public var count: Int
        /// The oldest item: its session name (or "Owner ask"), its text, and `opapp://s/<node>/<session>` to open it.
        public var topTitle: String
        public var topText: String
        public var topLink: String?

        public init(count: Int, topTitle: String, topText: String, topLink: String?) {
            self.count = count
            self.topTitle = topTitle
            self.topText = topText
            self.topLink = topLink
        }
    }

    /// The mesh it is about: the page's host, or "demo mesh".
    public var mesh: String

    public init(mesh: String) {
        self.mesh = mesh
    }
}
#endif
