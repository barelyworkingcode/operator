import Foundation

/// A single disclosure entry on the Privacy & Data screen.
public struct PrivacyItem: Equatable, Sendable, Identifiable {
    public let id: String
    public let title: String
    public let detail: String

    public init(id: String, title: String, detail: String) {
        self.id = id
        self.title = title
        self.detail = detail
    }
}

/// A grouped section on the Privacy & Data screen.
public struct PrivacySection: Equatable, Sendable, Identifiable {
    public let id: String
    public let title: String
    public let items: [PrivacyItem]
    public let footer: String?

    public init(id: String, title: String, items: [PrivacyItem], footer: String? = nil) {
        self.id = id
        self.title = title
        self.items = items
        self.footer = footer
    }
}

/// Exact disclosure of what the app keeps on this device, what stays in memory,
/// and what leaves the device (DESIGN.md §1, §4.2). Foundation-only so Linux tests can check it.
public enum PrivacyInfo {
    /// Keychain service name used for optional dev-page cookies (never synced to iCloud).
    public static let keychainService = "com.barelyworkingcode.operator.page"

    public static let sections: [PrivacySection] = [
        PrivacySection(
            id: "local-state",
            title: "On this device",
            items: [
                PrivacyItem(
                    id: "embedded-tailnet",
                    title: "Embedded tailnet state",
                    detail: "When you join your tailnet (as your Tailscale account, or as human-<label> with tag:op-human), Tailscale node state is stored in a local 0700 directory on this device only (excluded from iCloud backup). Your one-time Tailscale auth key is passed once at join, dropped immediately, and never stored. Forget tailnet logs out and deletes this directory."
                ),
                PrivacyItem(
                    id: "preferences",
                    title: "Preferences (UserDefaults)",
                    detail: "Your chief's tailnet URL, device label, active connection mode (chief tailnet, dev page, or demo), app lock on or off and idle timeout, appearance, and session grouping."
                ),
                PrivacyItem(
                    id: "memory-only",
                    title: "Transcripts and images",
                    detail: "Session lists, inbox items, chat transcripts, tool outputs and images are kept in memory only and cleared when the app closes."
                ),
            ]
        ),
        PrivacySection(
            id: "keychain",
            title: "In the Keychain",
            items: [
                PrivacyItem(
                    id: "dev-cookie",
                    title: "Optional dev page cookie",
                    detail: "Only when signed in to a local or dev node with a key link: its op_page cookie is stored for this device only and deleted when you disconnect or switch sources."
                ),
            ],
            footer: "Keychain items use service \(keychainService) with ThisDeviceOnly accessibility and are never backed up to iCloud."
        ),
        PrivacySection(
            id: "network",
            title: "What leaves the device",
            items: [
                PrivacyItem(
                    id: "chief-only",
                    title: "Only to your chief's page",
                    detail: "WebSocket frames (/ws, contract docs/app-api.json) over your embedded tailnet or local dev network. Messages, question answers, ask decisions and terminal input go only to the node you connected to."
                ),
                PrivacyItem(
                    id: "reports",
                    title: "Reports you send",
                    detail: "Only when you press Send on a report: a picture of the screen you were on, the last 40 actions and errors, the app version and build and your note go to your chief on your own node and stay there with its messages. Your chief's AI model reads them. Until then the actions and errors are in memory only."
                ),
                PrivacyItem(
                    id: "usage-counts",
                    title: "Usage counts",
                    detail: "Which screens and features you open, as a fixed name and a number per day, go to your own node and are kept there for 90 days. No titles, paths or typed text. Your chief's AI model reads the counts for the weekly summary."
                ),
                PrivacyItem(
                    id: "no-third-party",
                    title: "No third-party servers",
                    detail: "Tailscale log upload (logtail) is disabled. No third-party analytics and no crash reporting service. Your chief sends push banners through Apple's Push Notification service (APNs); Apple sees the device token, the app's bundle id, the time, the notification title and body text (no secrets or session output), and the chief's signed provider token. While the app is open, notifications are local."
                ),
                PrivacyItem(
                    id: "device-data",
                    title: "Calendar, Reminders and Contacts",
                    detail: "Only in Voice Mode on iPhone, and only when your assistant asks: the events, reminders or contacts it asked for are read on this device and sent as a message to that Voice Mode session on your chief. Access is asked the first time and can be turned off in iOS Settings › Operator."
                ),
                PrivacyItem(
                    id: "client-only",
                    title: "Client only",
                    detail: "This app never hosts sessions, runs jobs, starts workers or speaks the node wire (port 7180)."
                ),
            ]
        ),
        PrivacySection(
            id: "revocation",
            title: "If this device is lost",
            items: [
                PrivacyItem(
                    id: "revoke-tailscale",
                    title: "1. Remove from Tailscale",
                    detail: "Remove the device (human-<label>) in the Tailscale admin console to cut off network reach immediately."
                ),
                PrivacyItem(
                    id: "revoke-erase",
                    title: "2. Erase the device",
                    detail: "Use Find My to erase the lost phone or Mac."
                ),
            ]
        ),
    ]
}
