#if canImport(LocalAuthentication) && canImport(SwiftUI)
import Foundation
import LocalAuthentication
import OperatorCore

enum Biometry {
    static var enrolled: Bool {
        LAContext().canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: nil)
    }
}

/// Face ID or Touch ID, else the device passcode (D3). The context of the last unlock is kept for the
/// session's `approve` signatures (§1.5) and dropped when the app locks.
public final class LocalAuthenticator: Authenticator, @unchecked Sendable {
    private let guardLock = NSLock()
    private var current: LAContext?

    public init() {}

    public func authenticate(reason: String) async throws -> Bool {
        let ctx = LAContext()
        do {
            let ok = try await ctx.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason)
            if ok { keep(ctx) }
            return ok
        } catch let e as LAError where e.code == .userCancel || e.code == .appCancel || e.code == .systemCancel
                                    || e.code == .authenticationFailed || e.code == .userFallback {
            return false
        }
    }

    /// The unlocked context, for signing with the `approve` key without a further prompt.
    public var context: LAContext? {
        guardLock.lock()
        defer { guardLock.unlock() }
        return current
    }

    public func invalidate() {
        guardLock.lock()
        let c = current
        current = nil
        guardLock.unlock()
        c?.invalidate()
    }

    private func keep(_ ctx: LAContext) {
        guardLock.lock()
        let old = current
        current = ctx
        guardLock.unlock()
        old?.invalidate()
    }
}
#endif
