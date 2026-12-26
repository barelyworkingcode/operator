#if os(iOS) && canImport(ActivityKit)
import ActivityKit
import AppIntents
import Foundation

/// Live Activity attributes for a pinned/followed session (Lock Screen and Dynamic Island, DESIGN §5.3).
/// With no push (D6) the app updates it only while open; it goes stale an hour after the last update.
public struct SessionActivityAttributes: ActivityAttributes {
    public struct ContentState: Codable, Hashable, Sendable {
        public var state: String
        public var stateLabel: String
        public var detail: String
        public var isLive: Bool

        public init(state: String, stateLabel: String, detail: String, isLive: Bool) {
            self.state = state
            self.stateLabel = stateLabel
            self.detail = detail
            self.isLive = isLive
        }
    }

    public var sessionName: String
    public var node: String
    public var mesh: String
    /// Deep link `opapp://s/<node>/<session>` opened on tap.
    public var link: String
    /// A `SessionRole` raw value; nil on an activity started by an older build.
    public var role: String?

    public init(sessionName: String, node: String, mesh: String, link: String, role: String? = nil) {
        self.sessionName = sessionName
        self.node = node
        self.mesh = mesh
        self.link = link
        self.role = role
    }
}

/// Voice Mode's Live Activity: only the label changes.
public struct VoiceActivityAttributes: ActivityAttributes {
    public struct ContentState: Codable, Hashable, Sendable {
        /// Ready, Listening, Thinking, Speaking, Confirming or Reconnecting.
        public var label: String

        public init(label: String) {
            self.label = label
        }
    }

    public init() {}
}

public extension Notification.Name {
    /// Posted by `VoiceControlIntent` with `userInfo["control"]`: `talk`, `mute` or `end`.
    static let opVoiceControl = Notification.Name("com.barelyworkingcode.operator.voice-control")
}

/// A Talk, Mute or End button on the Voice Mode Live Activity. It runs in the app, without unlocking.
@available(iOS 17, *)
public struct VoiceControlIntent: LiveActivityIntent {
    public static let title: LocalizedStringResource = "Voice Mode control"

    @Parameter(title: "Control")
    public var control: String

    public init() {
        control = ""
    }

    public init(control: String) {
        self.control = control
    }

    public func perform() async throws -> some IntentResult {
        NotificationCenter.default.post(name: .opVoiceControl, object: nil, userInfo: ["control": control])
        return .result()
    }
}
#endif
