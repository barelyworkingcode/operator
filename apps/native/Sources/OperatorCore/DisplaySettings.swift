import Foundation
import Observation

/// Reading text size, as the page's `size` setting: a scale on the platform's own sizes.
public enum TextSize: String, CaseIterable, Identifiable, Sendable {
    case small, standard = "default", large, xlarge
    public var id: String { rawValue }

    public var scale: Double {
        switch self {
        case .small: return 0.93
        case .standard: return 1
        case .large: return 1.1
        case .xlarge: return 1.22
        }
    }

    public var label: String {
        switch self {
        case .small: return "Small"
        case .standard: return "Default"
        case .large: return "Large"
        case .xlarge: return "Extra Large"
        }
    }

    /// A base point size scaled, to the half point.
    public func points(_ base: Double) -> Double { (base * scale * 2).rounded() / 2 }
}

/// Reading font family, as the page's `font` setting. Code keeps the mono face.
public enum FontFamily: String, CaseIterable, Identifiable, Sendable {
    case system, rounded, serif
    public var id: String { rawValue }
    public var label: String { rawValue.capitalized }
}

/// Row spacing, as the page's `density` setting.
public enum Density: String, CaseIterable, Identifiable, Sendable {
    case comfortable, compact
    public var id: String { rawValue }
    public var label: String { rawValue.capitalized }

    /// Space between transcript entries.
    public var entrySpacing: Double { self == .compact ? 5 : 10 }
    /// Inner padding of a chat bubble.
    public var bubblePadding: Double { self == .compact ? 7 : 10 }
    /// Vertical padding of a sidebar row.
    public var rowPadding: Double { self == .compact ? 0 : 2 }
    /// Line spacing of chat text.
    public var lineSpacing: Double { self == .compact ? 0 : 2 }
}

/// The art behind the native shell's headers (iPhone and iPad).
public enum Backdrop: String, CaseIterable, Identifiable, Sendable {
    case none, mesh, ridge, dawn
    public var id: String { rawValue }
    public var label: String { rawValue.capitalized }
}

/// Terminal font size in points: 9 to 24, 13 by default.
public enum TerminalFontSize {
    public static let range = 9.0...24.0
    public static let standard = 13.0

    public static func clamped(_ size: Double) -> Double { min(max(size, range.lowerBound), range.upperBound) }
}

/// Workspace page zoom: 0.7 to 2.0 in steps of 0.1, 1.0 by default.
public enum PageZoom {
    public static let range = 0.7...2.0
    public static let standard = 1.0

    public static func clamped(_ zoom: Double) -> Double { min(max((zoom * 10).rounded() / 10, range.lowerBound), range.upperBound) }
}

/// The owner's look settings, kept in UserDefaults. Views read them through `AppModel.display` and redraw on change.
@MainActor
@Observable
public final class DisplaySettings {
    static let textSizeKey = "display.textSize"
    static let fontFamilyKey = "display.fontFamily"
    static let densityKey = "display.density"
    static let terminalFontSizeKey = "display.terminalFontSize"
    static let pageZoomKey = "display.pageZoom"
    static let backdropKey = "display.backdrop"

    public var textSize: TextSize { didSet { defaults.set(textSize.rawValue, forKey: Self.textSizeKey) } }
    public var fontFamily: FontFamily { didSet { defaults.set(fontFamily.rawValue, forKey: Self.fontFamilyKey) } }
    public var density: Density { didSet { defaults.set(density.rawValue, forKey: Self.densityKey) } }
    public var backdrop: Backdrop { didSet { defaults.set(backdrop.rawValue, forKey: Self.backdropKey) } }
    public private(set) var terminalFontSize: Double {
        didSet { defaults.set(terminalFontSize, forKey: Self.terminalFontSizeKey) }
    }
    public private(set) var pageZoom: Double { didSet { defaults.set(pageZoom, forKey: Self.pageZoomKey) } }

    @ObservationIgnored private let defaults: UserDefaults

    public init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        textSize = defaults.string(forKey: Self.textSizeKey).flatMap(TextSize.init(rawValue:)) ?? .standard
        fontFamily = defaults.string(forKey: Self.fontFamilyKey).flatMap(FontFamily.init(rawValue:)) ?? .system
        density = defaults.string(forKey: Self.densityKey).flatMap(Density.init(rawValue:)) ?? .comfortable
        backdrop = defaults.string(forKey: Self.backdropKey).flatMap(Backdrop.init(rawValue:)) ?? .mesh
        let t = defaults.double(forKey: Self.terminalFontSizeKey)
        terminalFontSize = t > 0 ? TerminalFontSize.clamped(t) : TerminalFontSize.standard
        let z = defaults.double(forKey: Self.pageZoomKey)
        pageZoom = z > 0 ? PageZoom.clamped(z) : PageZoom.standard
    }

    public func setTerminalFontSize(_ size: Double) { terminalFontSize = TerminalFontSize.clamped(size.rounded()) }
    public func biggerTerminalText() { setTerminalFontSize(terminalFontSize + 1) }
    public func smallerTerminalText() { setTerminalFontSize(terminalFontSize - 1) }
    public func resetTerminalText() { terminalFontSize = TerminalFontSize.standard }

    public var canEnlargeTerminalText: Bool { terminalFontSize < TerminalFontSize.range.upperBound }
    public var canShrinkTerminalText: Bool { terminalFontSize > TerminalFontSize.range.lowerBound }

    public func setPageZoom(_ zoom: Double) { pageZoom = PageZoom.clamped(zoom) }
    public func zoomIn() { setPageZoom(pageZoom + 0.1) }
    public func zoomOut() { setPageZoom(pageZoom - 0.1) }
    public func resetZoom() { pageZoom = PageZoom.standard }
}
