import Foundation

/// A ps row's `context`: the fill of the model's window after the last turn that reported one.
public struct ContextFill: Codable, Sendable, Equatable {
    public var used: Int
    /// 0 when the tool reports no window.
    public var window: Int
    /// Not capped at 100; 0 when `window` is 0.
    public var percent: Double
    public var model: String?

    public init(used: Int, window: Int, percent: Double, model: String? = nil) {
        self.used = used
        self.window = window
        self.percent = percent
        self.model = model
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        used = try c.decodeIfPresent(Int.self, forKey: .used) ?? 0
        window = try c.decodeIfPresent(Int.self, forKey: .window) ?? 0
        percent = try c.decodeIfPresent(Double.self, forKey: .percent) ?? 0
        model = try c.decodeIfPresent(String.self, forKey: .model)
    }

    enum CodingKeys: String, CodingKey { case used, window, percent, model }

    /// No turn has reported a fill yet.
    public var isEmpty: Bool { used == 0 && window == 0 }

    /// Used over window when both are known, else the wire's percent (0 to 100) as a share; not capped.
    private var share: Double { window > 0 ? Double(used) / Double(window) : percent / 100 }

    /// The ring's fill, 0 to 1.
    public var fraction: Double { min(max(share, 0), 1) }

    /// How full, as the page's ring: critical from 90%, high from 70%.
    public enum Level: String, Sendable { case normal, high, critical }

    public var level: Level { share >= 0.9 ? .critical : share >= 0.7 ? .high : .normal }

    /// "43k of 1M (4.3%)", or "43k" when the tool reports no window.
    public var summary: String {
        guard window > 0 else { return GaugeText.tokens(used) }
        return "\(GaugeText.tokens(used)) of \(GaugeText.tokens(window)) (\(GaugeText.percent(percent)))"
    }
}

/// A ps row's `cache`: the clock of the prompt cache, as of the last turn that read or wrote it.
public struct CacheClock: Codable, Sendable, Equatable {
    /// "5m" or "1h"; empty until a call that wrote reports it.
    public var tier: String
    public var ttlS: Int
    public var at: String?
    public var expiresAt: String?
    public var readPct: Double

    enum CodingKeys: String, CodingKey {
        case tier, at
        case ttlS = "ttl_s"
        case expiresAt = "expires_at"
        case readPct = "read_pct"
    }

    public init(tier: String, ttlS: Int, at: String? = nil, expiresAt: String? = nil, readPct: Double = 0) {
        self.tier = tier
        self.ttlS = ttlS
        self.at = at
        self.expiresAt = expiresAt
        self.readPct = readPct
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        tier = try c.decodeIfPresent(String.self, forKey: .tier) ?? ""
        ttlS = try c.decodeIfPresent(Int.self, forKey: .ttlS) ?? 0
        at = try c.decodeIfPresent(String.self, forKey: .at)
        expiresAt = try c.decodeIfPresent(String.self, forKey: .expiresAt)
        readPct = try c.decodeIfPresent(Double.self, forKey: .readPct) ?? 0
    }

    public enum Phase: Sendable, Equatable {
        /// No turn has touched the cache, or the tier is not known.
        case unknown
        case warm(remaining: TimeInterval)
        case cold
    }

    public func phase(at now: Date) -> Phase {
        guard let end = WireTime.parse(expiresAt) else { return .unknown }
        let left = end.timeIntervalSince(now)
        return left > 0 ? .warm(remaining: left) : .cold
    }

    /// The fraction of the tier still warm, 0 to 1.
    public func remainingFraction(at now: Date) -> Double {
        guard ttlS > 0, case .warm(let left) = phase(at: now) else { return 0 }
        return min(left / Double(ttlS), 1)
    }

    /// "cache 12:34", "cache cold", or nil when nothing is known.
    public func label(at now: Date) -> String? {
        switch phase(at: now) {
        case .unknown: return nil
        case .warm(let left): return "cache \(GaugeText.countdown(left))"
        case .cold: return "cache cold"
        }
    }
}

/// Text for the gauges: tokens, percents, countdowns.
public enum GaugeText {
    /// 950 → "950", 1500 → "1.5k", 43279 → "43k", 1000000 → "1M", 1500000 → "1.5M".
    public static func tokens(_ n: Int) -> String {
        if n < 1000 { return String(n) }
        if n < 10000 { return trimmed(Double(n) / 1000) + "k" }
        if n < 1_000_000 { return String(Int((Double(n) / 1000).rounded())) + "k" }
        return trimmed(Double(n) / 1_000_000) + "M"
    }

    /// 4.3 → "4.3%", 42.0 → "42%".
    public static func percent(_ p: Double) -> String { trimmed(p) + "%" }

    /// 754 s → "12:34", 3725 s → "1:02:05"; never negative.
    public static func countdown(_ t: TimeInterval) -> String {
        let s = max(0, Int(t.rounded(.up)))
        let h = s / 3600, m = (s % 3600) / 60, sec = s % 60
        let ss = sec < 10 ? "0\(sec)" : "\(sec)"
        if h > 0 { return "\(h):\(m < 10 ? "0\(m)" : "\(m)"):\(ss)" }
        return "\(m):\(ss)"
    }

    /// One decimal, with a trailing ".0" dropped.
    static func trimmed(_ v: Double) -> String {
        let r = (v * 10).rounded() / 10
        return r == r.rounded() ? String(Int(r)) : String(format: "%.1f", r)
    }
}
