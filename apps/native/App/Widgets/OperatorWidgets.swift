import ActivityKit
import AppIntents
import OperatorActivity
import SwiftUI
import WidgetKit

@main
struct OperatorWidgets: WidgetBundle {
    var body: some Widget {
        InboxLiveActivity()
        SessionLiveActivity()
        VoiceLiveActivity()
    }
}

/// What waits in the inbox: the count, and the question or ask waiting longest. A tap opens it in the app.
struct InboxLiveActivity: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: InboxActivityAttributes.self) { context in
            Banner(state: context.state, mesh: context.attributes.mesh, stale: context.isStale)
                .padding()
                .widgetURL(link(context.state))
        } dynamicIsland: { context in
            DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    Image(systemName: "questionmark.bubble.fill").foregroundStyle(.orange)
                }
                DynamicIslandExpandedRegion(.trailing) {
                    Text("\(context.state.count) waiting").font(.caption).monospacedDigit()
                }
                DynamicIslandExpandedRegion(.bottom) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(context.state.topTitle).font(.headline).lineLimit(1)
                        Text(context.state.topText).font(.subheadline).foregroundStyle(.secondary).lineLimit(2)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
            } compactLeading: {
                Image(systemName: "questionmark.bubble.fill").foregroundStyle(.orange)
            } compactTrailing: {
                Text("\(context.state.count)").monospacedDigit()
            } minimal: {
                Text("\(context.state.count)").monospacedDigit().foregroundStyle(.orange)
            }
            .widgetURL(link(context.state))
        }
    }

    private func link(_ s: InboxActivityAttributes.ContentState) -> URL? {
        s.topLink.flatMap(URL.init(string:))
    }
}

private struct Banner: View {
    let state: InboxActivityAttributes.ContentState
    let mesh: String
    let stale: Bool

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: "questionmark.bubble.fill").font(.title2).foregroundStyle(.orange)
            VStack(alignment: .leading, spacing: 2) {
                Text(state.topTitle).font(.headline).lineLimit(1)
                Text(state.topText).font(.subheadline).foregroundStyle(.secondary).lineLimit(2)
                Text(footer).font(.caption2).monospacedDigit().foregroundStyle(.secondary)
            }
            Spacer(minLength: 0)
            Text("\(state.count)").font(.title.weight(.semibold)).monospacedDigit()
        }
    }

    private var footer: String {
        stale ? "\(mesh) · open Operator to refresh" : "\(mesh) · \(state.count) waiting"
    }
}

/// A pinned/followed session on the Lock Screen and Dynamic Island (DESIGN §5.3).
/// Updates only while the app is open (D6); tapping opens that session.
struct SessionLiveActivity: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: SessionActivityAttributes.self) { context in
            SessionBanner(
                sessionName: context.attributes.sessionName,
                role: context.attributes.role,
                node: context.attributes.node,
                mesh: context.attributes.mesh,
                state: context.state,
                stale: context.isStale
            )
            .padding()
            .overlay(alignment: .top) { RoleLine(role: context.attributes.role, state: context.state.state) }
            .widgetURL(URL(string: context.attributes.link))
        } dynamicIsland: { context in
            DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    HStack(spacing: 4) {
                        RoleGlyphText(role: context.attributes.role, state: context.state.state)
                        Image(systemName: Self.symbolName(for: context.state.state))
                            .foregroundStyle(Self.color(for: context.state.state))
                    }
                }
                DynamicIslandExpandedRegion(.trailing) {
                    Text(context.state.stateLabel)
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(Self.color(for: context.state.state))
                }
                DynamicIslandExpandedRegion(.bottom) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("\(context.attributes.sessionName) · \(context.attributes.node)")
                            .font(.headline)
                            .lineLimit(1)
                        Text(context.state.detail)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                            .lineLimit(2)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
            } compactLeading: {
                Image(systemName: Self.symbolName(for: context.state.state))
                    .foregroundStyle(Self.color(for: context.state.state))
            } compactTrailing: {
                Text(context.attributes.sessionName)
                    .font(.caption2.weight(.medium))
                    .lineLimit(1)
            } minimal: {
                Image(systemName: Self.symbolName(for: context.state.state))
                    .foregroundStyle(Self.color(for: context.state.state))
            }
            .widgetURL(URL(string: context.attributes.link))
        }
    }

    static func symbolName(for state: String) -> String {
        switch state {
        case "needs-you": return "questionmark.bubble.fill"
        case "stalled": return "exclamationmark.triangle.fill"
        case "busy", "starting": return "bolt.fill"
        case "idle": return "checkmark.circle.fill"
        case "running", "attached": return "terminal.fill"
        default: return "stop.circle.fill"
        }
    }

    static func color(for state: String) -> Color {
        switch state {
        case "needs-you": return .orange
        case "stalled": return .red
        case "busy", "starting": return .blue
        case "idle": return .green
        case "running", "attached": return .teal
        default: return .secondary
        }
    }
}

private struct SessionBanner: View {
    let sessionName: String
    let role: String?
    let node: String
    let mesh: String
    let state: SessionActivityAttributes.ContentState
    let stale: Bool

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: SessionLiveActivity.symbolName(for: state.state))
                .font(.title2)
                .foregroundStyle(SessionLiveActivity.color(for: state.state))
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    RoleGlyphText(role: role, state: state.state)
                    Text(sessionName).font(.headline).lineLimit(1)
                    Text(state.stateLabel)
                        .font(.caption2.weight(.semibold))
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Capsule().fill(SessionLiveActivity.color(for: state.state).opacity(0.18)))
                        .foregroundStyle(SessionLiveActivity.color(for: state.state))
                }
                Text(state.detail).font(.subheadline).foregroundStyle(.secondary).lineLimit(2)
                Text(footer).font(.caption2).monospacedDigit().foregroundStyle(.secondary)
            }
            Spacer(minLength: 0)
        }
    }

    private var footer: String {
        stale ? "\(node) · open Operator to refresh" : "\(node) · \(mesh)"
    }
}

/// The session's role glyph in its role colour; nothing on an activity started before roles were carried.
private struct RoleGlyphText: View {
    @Environment(\.colorScheme) private var scheme
    let role: String?
    let state: String

    var body: some View {
        if let r = role.flatMap(SessionRole.init(rawValue:)) {
            Text(verbatim: r.glyph)
                .foregroundStyle(roleColor(r, state: state, scheme: scheme))
                .accessibilityLabel(r.title)
        }
    }
}

/// The 2pt line in the role colour along the banner's top edge.
private struct RoleLine: View {
    @Environment(\.colorScheme) private var scheme
    let role: String?
    let state: String

    var body: some View {
        if let r = role.flatMap(SessionRole.init(rawValue:)) {
            Rectangle().fill(roleColor(r, state: state, scheme: scheme)).frame(height: 2).accessibilityHidden(true)
        }
    }
}

private func roleColor(_ role: SessionRole, state: String, scheme: ColorScheme) -> Color {
    let c = role.rgb(waiting: state == "needs-you", dark: scheme == .dark)
    return Color(red: c.r, green: c.g, blue: c.b)
}

/// Voice Mode on the Lock Screen and in the Dynamic Island, with Talk, Mute and End that work without unlocking.
struct VoiceLiveActivity: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: VoiceActivityAttributes.self) { context in
            VStack(alignment: .leading, spacing: 8) {
                Label(context.state.label, systemImage: "waveform").font(.headline)
                VoiceButtons()
            }
            .padding()
            .widgetURL(URL(string: "opapp://voice"))
        } dynamicIsland: { context in
            DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    Image(systemName: "waveform").foregroundStyle(.teal)
                }
                DynamicIslandExpandedRegion(.trailing) {
                    Text(context.state.label).font(.caption.weight(.semibold))
                }
                DynamicIslandExpandedRegion(.bottom) {
                    VoiceButtons()
                }
            } compactLeading: {
                Image(systemName: "waveform").foregroundStyle(.teal)
            } compactTrailing: {
                Text(context.state.label).font(.caption2).lineLimit(1)
            } minimal: {
                Image(systemName: "waveform").foregroundStyle(.teal)
            }
            .widgetURL(URL(string: "opapp://voice"))
        }
    }
}

private struct VoiceButtons: View {
    var body: some View {
        HStack {
            Button(intent: VoiceControlIntent(control: "talk")) { Label("Talk", systemImage: "mic.fill") }
            Button(intent: VoiceControlIntent(control: "mute")) { Label("Mute", systemImage: "mic.slash.fill") }
            Button(intent: VoiceControlIntent(control: "end")) { Label("End", systemImage: "xmark.circle.fill") }
        }
        .font(.caption)
    }
}
