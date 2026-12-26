import Foundation

/// Whether the app lock (D3) applies: when the owner turned it on in Settings, or when `OP_APP_LOCK=1` asks
/// for it to test the lock. Off by default. Foundation only, so it builds and tests on Linux.
public enum LockPolicy {
    public static let variable = "OP_APP_LOCK"

    public static func applies(environment: [String: String], enabled: Bool) -> Bool {
        enabled || environment[variable] == "1"
    }

    /// The decision for this process.
    public static func appliesHere(enabled: Bool) -> Bool {
        applies(environment: ProcessInfo.processInfo.environment, enabled: enabled)
    }
}
