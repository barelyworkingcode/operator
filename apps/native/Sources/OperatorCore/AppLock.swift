import Foundation
import Observation

/// Proves the owner is holding the device. The app's is LocalAuthentication (Face ID or Touch ID, OperatorUI):
/// one evaluation unlocks the app and, through the same `LAContext`, the `approve` key for the session (D3).
public protocol Authenticator: Sendable {
    /// True when the owner passed; false when they cancelled or failed. Throws when the device cannot ask.
    func authenticate(reason: String) async throws -> Bool
}

/// The app lock of DESIGN.md §3.4 (D3): locked when the app starts, unlocked by one authentication, and locked
/// again once the app has been closed or idle for `idleTimeout` (15 minutes by default).
///
/// The UI calls `activity()` on input, `backgrounded()` and `foregrounded()` on scene phase changes, and `check()`
/// on a timer; it shows nothing while `isUnlocked` is false. `onLock` is where it drops its `LAContext`.
@MainActor
@Observable
public final class AppLock {
    public enum State: Sendable, Equatable {
        case locked, unlocking, unlocked
    }

    public static let defaultIdleTimeout: TimeInterval = 15 * 60

    public private(set) var state: State = .locked
    /// Seconds without activity, or closed, before the app locks. Changing it applies at the next `check`.
    public var idleTimeout: TimeInterval
    /// Whether idle and closed time lock the app. False while App Lock is off.
    public var isArmed = true
    /// The last authentication error, for the lock screen.
    public private(set) var lastError: String?

    @ObservationIgnored public var onLock: (@MainActor () -> Void)?
    @ObservationIgnored private let authenticator: Authenticator
    @ObservationIgnored private let now: @Sendable () -> Date
    @ObservationIgnored private var lastActivity: Date

    public init(authenticator: Authenticator, idleTimeout: TimeInterval = AppLock.defaultIdleTimeout,
                now: @escaping @Sendable () -> Date = { Date() }) {
        self.authenticator = authenticator
        self.idleTimeout = idleTimeout
        self.now = now
        lastActivity = now()
    }

    public var isUnlocked: Bool { state == .unlocked }

    /// Asks the authenticator once. A second call while one is asking returns false.
    @discardableResult
    public func unlock(reason: String = "Unlock Operator") async -> Bool {
        switch state {
        case .unlocked: return true
        case .unlocking: return false
        case .locked: break
        }
        state = .unlocking
        do {
            let ok = try await authenticator.authenticate(reason: reason)
            guard state == .unlocking else { return false } // locked while asking
            state = ok ? .unlocked : .locked
            lastError = ok ? nil : "not unlocked"
        } catch {
            guard state == .unlocking else { return false }
            state = .locked
            lastError = error.localizedDescription
        }
        if state == .unlocked { lastActivity = now() }
        return state == .unlocked
    }

    public func lock() {
        guard state != .locked else { return }
        state = .locked
        onLock?()
    }

    /// The owner did something: the idle clock starts again.
    public func activity() {
        guard state == .unlocked else { return }
        lastActivity = now()
    }

    /// The app went to the background: the closed time counts from now.
    public func backgrounded() {
        activity()
    }

    public func foregrounded() {
        check()
    }

    /// Locks when the app has been idle or closed for `idleTimeout`.
    public func check() {
        guard isArmed, state == .unlocked, now().timeIntervalSince(lastActivity) >= idleTimeout else { return }
        lock()
    }

    /// Seconds until `check` would lock, for a timer; nil while locked.
    public var remaining: TimeInterval? {
        guard state == .unlocked else { return nil }
        return max(0, idleTimeout - now().timeIntervalSince(lastActivity))
    }
}
