import Foundation

/// One quota window of a tool (`usage`, docs/PROTOCOL.md).
public struct UsageWindow: Codable, Sendable, Equatable, Identifiable {
    public var name: String
    public var label: String
    /// Percent used.
    public var used: Double
    /// Unix seconds; absent when the tool gives no reset.
    public var resetsAt: Int64?

    public var id: String { name }

    enum CodingKeys: String, CodingKey {
        case name, label, used
        case resetsAt = "resets_at"
    }

    public init(name: String, label: String, used: Double, resetsAt: Int64? = nil) {
        self.name = name
        self.label = label
        self.used = used
        self.resetsAt = resetsAt
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decode(String.self, forKey: .name)
        label = try c.decodeIfPresent(String.self, forKey: .label) ?? ""
        used = try c.decodeIfPresent(Double.self, forKey: .used) ?? 0
        resetsAt = try c.decodeIfPresent(Int64.self, forKey: .resetsAt)
    }

    public var displayLabel: String { label.isEmpty ? name : label }

    /// The bar's percent, rounded and held to 0...100.
    public var percent: Int { Int(min(max(used, 0), 100).rounded()) }

    public enum Level: Sendable, Equatable { case ok, warn, crit }

    /// As the page colours the bar: over 95 critical, over 80 a warning.
    public var level: Level { used > 95 ? .crit : used > 80 ? .warn : .ok }

    /// "resets now", "resets in 2 h 5 m", or the day and hour when more than a day away.
    public func resets(now: Date) -> String? {
        guard let resetsAt else { return nil }
        let at = Date(timeIntervalSince1970: TimeInterval(resetsAt))
        let left = at.timeIntervalSince(now)
        if left <= 0 { return "resets now" }
        if left < 86400 {
            let m = Int((left / 60).rounded())
            return "resets in \(m / 60) h \(m % 60) m"
        }
        return "resets " + at.formatted(.dateTime.month(.abbreviated).day().hour())
    }
}

/// One tool's reading.
public struct UsageReading: Codable, Sendable, Equatable, Identifiable {
    public var tool: String
    public var label: String
    public var windows: [UsageWindow]
    /// Unix seconds; absent when unset.
    public var takenAt: Int64?
    public var stale: Bool

    public var id: String { tool }

    enum CodingKeys: String, CodingKey {
        case tool, label, windows, stale
        case takenAt = "taken_at"
    }

    public init(tool: String, label: String, windows: [UsageWindow], takenAt: Int64? = nil, stale: Bool = false) {
        self.tool = tool
        self.label = label
        self.windows = windows
        self.takenAt = takenAt
        self.stale = stale
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        tool = try c.decode(String.self, forKey: .tool)
        label = try c.decodeIfPresent(String.self, forKey: .label) ?? ""
        windows = try c.decodeIfPresent([UsageWindow].self, forKey: .windows) ?? []
        takenAt = try c.decodeIfPresent(Int64.self, forKey: .takenAt)
        stale = try c.decodeIfPresent(Bool.self, forKey: .stale) ?? false
    }

    public var displayLabel: String { label.isEmpty ? tool : label }
}

public struct UsageResult: Codable, Sendable, Equatable {
    public var tools: [UsageReading]

    public init(tools: [UsageReading]) {
        self.tools = tools
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        tools = try c.decodeIfPresent([UsageReading].self, forKey: .tools) ?? []
    }

    enum CodingKeys: String, CodingKey { case tools }
}
