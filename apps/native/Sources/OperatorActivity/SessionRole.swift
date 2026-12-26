import Foundation

/// Who a session is in the mesh, as the page's Atelier Deck marks it: the chief of staff, a topic's lead, or a worker.
public enum SessionRole: String, Sendable {
    case chief, topicPM = "pm", worker

    /// From the `ps` fields: a chief that leads or sits in a topic is that topic's PM.
    public init(role: String?, leadOf: String?, topic: String?) {
        guard role == "chief" else { self = .worker; return }
        let inTopic = !(leadOf ?? "").isEmpty || !(topic ?? "").isEmpty
        self = inTopic ? .topicPM : .chief
    }

    public var glyph: String {
        switch self {
        case .chief: return "◆"
        case .topicPM: return "▲"
        case .worker: return "●"
        }
    }

    public var title: String {
        switch self {
        case .chief: return "Chief"
        case .topicPM: return "Topic PM"
        case .worker: return "Worker"
        }
    }

    /// The role colour, sRGB 0...1. A worker that needs you turns amber. The light values are darker so the
    /// glyph and hairline keep 3:1 on white.
    public func rgb(waiting: Bool, dark: Bool = true) -> (r: Double, g: Double, b: Double) {
        switch self {
        case .chief: return Self.rgb(dark ? 0x6eb2ff : 0x0b62c4)
        case .topicPM: return Self.rgb(dark ? 0xbd98ff : 0x7a4fd6)
        case .worker where waiting: return Self.rgb(dark ? 0xf0b54a : 0xa86400)
        case .worker: return Self.rgb(dark ? 0x5cd692 : 0x1d8a52)
        }
    }

    private static func rgb(_ hex: UInt32) -> (r: Double, g: Double, b: Double) {
        (Double((hex >> 16) & 0xff) / 255, Double((hex >> 8) & 0xff) / 255, Double(hex & 0xff) / 255)
    }
}
