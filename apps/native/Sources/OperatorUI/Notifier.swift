#if canImport(UserNotifications) && canImport(SwiftUI)
import Foundation
import Observation
import os
import UserNotifications
#if os(macOS)
import AppKit
#elseif os(iOS)
import UIKit
#endif
import OperatorCore

private let log = Logger(subsystem: "com.barelyworkingcode.operator", category: "notifications")

private let notAllowed = "Not allowed: System Settings > Notifications > Operator"

/// What a notification error means to the owner; UNErrorDomain 1 is the system setting saying no.
private func describe(_ error: Error) -> String {
    let e = error as NSError
    if e.domain == UNErrorDomain, e.code == UNError.Code.notificationsNotAllowed.rawValue { return notAllowed }
    return e.localizedDescription
}

/// While the app is open, a new question or ask raises a local notification, and its tap opens the session.
/// What was already waiting when the app connected is in the inbox, not notified. With the app closed, the chief's
/// Apple push (iOS) is the only banner (D6); it is hidden while the app is in front.
@MainActor
@Observable
public final class Notifier {
    /// Questions and asks raised so far; the `.warning` haptic follows it.
    public private(set) var raised = 0
    /// What the system says about this app's notifications, for the Connect screen.
    public private(set) var status = "not started"
    @ObservationIgnored private var seen: Set<String> = []
    @ObservationIgnored private var since = Date()
    @ObservationIgnored private var liveSince: Date?
    @ObservationIgnored private var center: UNUserNotificationCenter?
    private let delegate = NotificationDelegate()

    /// After connecting, the inbox fills node by node; what arrives in this window was already waiting.
    static let settle: TimeInterval = 4

    /// Called each time the store goes live; the app sends its push token then.
    @ObservationIgnored var onLive: @MainActor () -> Void = {}

    public init() {}

    /// Sets the delegate, then asks for permission. A process with no bundle (`swift run OperatorMac`) has no
    /// notification center, so it only gets the haptic.
    func start(open: @escaping @MainActor (SessionRef) -> Void) {
        guard center == nil else { return }
        guard let id = Bundle.main.bundleIdentifier else {
            status = "unavailable: no app bundle (swift run)"
            log.info("no bundle identifier; notifications off")
            return
        }
        let c = UNUserNotificationCenter.current()
        delegate.open = open
        c.delegate = delegate
        center = c
        status = "asking"
        log.info("requesting authorization for \(id, privacy: .public)")
        c.requestAuthorization(options: [.alert, .sound, .badge]) { granted, error in
            if let error {
                log.error("authorization error: \(error.localizedDescription, privacy: .public)")
            } else {
                log.info("authorization granted: \(granted, privacy: .public)")
            }
            let text = error.map(describe)
            #if os(iOS)
            Task { @MainActor in UIApplication.shared.registerForRemoteNotifications() } // a token comes whatever the answer, so allowing later needs no relaunch
            #endif
            Task { @MainActor [weak self] in
                await self?.refreshStatus(error: text)
            }
        }
    }

    /// Reads the setting again (the owner may have changed it in System Settings); an error from asking comes first.
    func refreshStatus(error: String? = nil) async {
        guard let center else { return }
        let s = await center.notificationSettings()
        let text: String
        switch s.authorizationStatus {
        case .authorized: text = "authorized"
        case .denied: text = notAllowed
        case .notDetermined: text = "not determined"
        case .provisional: text = "provisional"
        default: text = "status \(s.authorizationStatus.rawValue)"
        }
        let st = error.map { $0 == text ? text : "\($0); \(text)" } ?? text
        status = st
        log.info("status: \(st, privacy: .public)")
    }

    /// The app came forward on iOS, where the socket was dropped: what was asked before now is already on screen.
    func reset() {
        since = Date()
    }

    /// The store went live or dropped. Items that arrive within `settle` of going live are the baseline;
    /// later ones are new whatever their time says.
    func connection(live: Bool) {
        liveSince = live ? Date() : nil
        if live { onLive() }
    }

    func update(_ inbox: [InboxItem], showing: SessionRef?) {
        let cutoff = since.addingTimeInterval(-5) // the node's clock and ours
        let settled = liveSince.map { Date().timeIntervalSince($0) > Self.settle } ?? false
        for item in inbox where !seen.contains(item.id) {
            seen.insert(item.id)
            guard settled || item.askedAt > cutoff else {
                log.debug("baseline, not notified: \(item.id, privacy: .public)")
                continue
            }
            if case .question(let ref, _, _) = item, ref == showing { continue }
            raised += 1
            post(item)
        }
    }

    /// The Dock badge on a Mac, the app icon badge on iOS: how many questions and asks wait.
    func badge(_ n: Int) {
        #if os(macOS)
        NSApplication.shared.dockTile.badgeLabel = n > 0 ? "\(n)" : nil
        #else
        center?.setBadgeCount(n) { error in
            if let error { log.error("badge: \(error.localizedDescription, privacy: .public)") }
        }
        #endif
    }

    /// For the Connect screen: proves the path from here to a banner.
    func test() {
        post(title: "Operator", subtitle: "test", body: "Notifications reach this device.",
             id: "test-\(UUID().uuidString)", session: nil)
    }

    private func post(_ item: InboxItem) {
        switch item {
        case .question(let ref, let row, let q):
            post(title: row.name, subtitle: ref.node, body: q.question, id: item.id, session: ref.description)
        case .ask(let node, let a):
            post(title: "Owner ask", subtitle: node, body: a.effect ?? a.command ?? a.method ?? "", id: item.id, session: nil)
        }
    }

    private func post(title: String, subtitle: String, body: String, id: String, session: String?) {
        guard let center else {
            log.info("not posted (no notification center): \(id, privacy: .public)")
            return
        }
        let c = UNMutableNotificationContent()
        c.title = title
        c.subtitle = subtitle
        c.body = body
        if let session { c.userInfo = ["session": session] }
        c.sound = .default
        log.info("posting \(id, privacy: .public)")
        center.add(UNNotificationRequest(identifier: id, content: c, trigger: nil)) { error in
            guard let error else { return }
            log.error("post failed: \(error.localizedDescription, privacy: .public)")
            let text = describe(error)
            Task { @MainActor [weak self] in self?.status = text }
        }
    }
}

final class NotificationDelegate: NSObject, UNUserNotificationCenterDelegate {
    var open: @MainActor (SessionRef) -> Void = { _ in }

    /// The app is in front: show the banner anyway (D6), except for a push, which the app's own local notification covers.
    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        if notification.request.trigger is UNPushNotificationTrigger { return completionHandler([]) }
        completionHandler([.banner, .list, .sound])
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                withCompletionHandler completionHandler: @escaping () -> Void) {
        let path = response.notification.request.content.userInfo["session"] as? String
        let open = self.open
        Task { @MainActor in
            if let path, let ref = SessionRef(path: path) { open(ref) }
        }
        completionHandler()
    }
}
#endif
