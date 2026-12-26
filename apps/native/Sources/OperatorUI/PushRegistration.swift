#if os(iOS) && canImport(SwiftUI)
import Foundation
import Observation
import os
import UIKit
import OperatorCore

private let log = Logger(subsystem: "com.barelyworkingcode.operator", category: "push")

/// The APNs device token iOS handed this launch, and who wants to hear when it arrives.
@MainActor
@Observable
final class PushRegistration {
    static let shared = PushRegistration()

    private(set) var token: Data?
    @ObservationIgnored var onToken: (@MainActor () -> Void)?
    /// The last registration result, shown in Settings, Notifications.
    var status = "not registered"

    static let env: String = {
        if let url = Bundle.main.url(forResource: "embedded", withExtension: "mobileprovision"),
           let data = try? Data(contentsOf: url),
           let env = PushEnvironment.fromProvisioningProfile(data: data) {
            return env
        }
        #if DEBUG
        return "sandbox"
        #else
        return "production"
        #endif
    }()

    func failed(_ message: String) { status = "no token: \(message)" }

    func received(_ token: Data) {
        self.token = token
        onToken?()
    }
}

/// Install with `@UIApplicationDelegateAdaptor(PushAppDelegate.self)`: iOS delivers the token here.
public final class PushAppDelegate: NSObject, UIApplicationDelegate {
    public func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
        Task { @MainActor in PushRegistration.shared.received(deviceToken) }
    }

    public func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
        log.error("push registration failed: \(error.localizedDescription, privacy: .public)")
        let message = error.localizedDescription
        Task { @MainActor in PushRegistration.shared.failed(message) }
    }
}
#endif
