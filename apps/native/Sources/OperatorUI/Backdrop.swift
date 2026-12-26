#if os(iOS) && canImport(SwiftUI)
import SwiftUI
import OperatorCore

/// The owner's backdrop behind a screen's header: from the top of the window to 120 pt below the safe area, fading out.
/// `strip` is its part behind the status bar alone, to lie over the rows so they do not run through the clock; where no
/// art shows (`art` false, None, Reduce Transparency, Increase Contrast) the strip is the system material.
/// Panes side by side show one picture: each is told where it starts in the window (`originX`) and how wide the window is.
struct BackdropBand: View {
    @Environment(AppModel.self) private var model
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.colorSchemeContrast) private var contrast
    var art = true
    var strip = false
    var originX: CGFloat = 0
    var window: CGFloat = 0

    var body: some View {
        let shown = art && model.display.backdrop != .none && !reduceTransparency && contrast != .increased
        if shown || strip {
            GeometryReader { g in
                let top = g.safeAreaInsets.top
                VStack(spacing: 0) {
                    Group {
                        if shown {
                            BackdropArt(backdrop: model.display.backdrop, header: top + BackdropArt.titleRow, originX: originX, window: window)
                        } else {
                            Rectangle().fill(.bar)
                        }
                    }
                    .frame(height: top + 120)
                    .mask(alignment: .top) {
                        VStack(spacing: 0) {
                            Color.black.frame(height: strip ? top : top + BackdropArt.titleRow)
                            LinearGradient(colors: [.black, .clear], startPoint: .top, endPoint: .bottom)
                                .frame(height: strip ? 12 : 120 - BackdropArt.titleRow)
                        }
                    }
                    Spacer(minLength: 0)
                }
                .ignoresSafeArea(.container, edges: [.top, .horizontal])
            }
            .allowsHitTesting(false)
            .accessibilityHidden(true)
        }
    }
}

/// The drawing itself. A swatch (`header` nil) is all picture. Behind a header the picture is at full strength only
/// where no bare text lies: above the title row, and in the trailing half beside the title, where the glass buttons
/// are. Over the rest lies a veil of the sky's palest colour, thick enough that secondary text on it keeps 3:1.
/// Every colour of the picture keeps 7:1 under primary text, so the clock reads anywhere on it.
struct BackdropArt: View {
    @Environment(\.colorScheme) private var scheme
    let backdrop: Backdrop
    /// Where the title row ends, from the top of the drawing.
    var header: CGFloat?
    /// Where this pane starts in the window, and the window's width when the pane does not reach its trailing edge.
    var originX: CGFloat = 0
    var window: CGFloat = 0

    /// A title row's height below the safe area: 16 pt of padding and a large title.
    static let titleRow: CGFloat = 60

    var body: some View {
        let dark = scheme == .dark
        Canvas { ctx, size in
            // the picture is as wide as the window; the pane shows its own part of it
            let wide = max(window, originX + size.width)
            var whole = ctx
            whole.translateBy(x: -originX, y: 0)
            let pen = Pen(ctx: whole, w: wide, h: size.height, foot: header.map { $0 - 6 } ?? size.height * 0.86, dark: dark)
            switch backdrop {
            case .none: return
            case .mesh: pen.mesh()
            case .ridge: pen.ridge()
            case .dawn: pen.dawn()
            }
            guard let header else { return }
            var veil = ctx
            veil.clipToLayer { mask in
                mask.addFilter(.blur(radius: 8))
                // below the title row
                mask.fill(Path(CGRect(x: -40, y: header - 6, width: size.width + 80, height: size.height)), with: .color(.black))
                // the leading half, where titles and their secondary lines are, thinning out towards the middle
                mask.fill(Path(CGRect(x: -40, y: header - Self.titleRow, width: size.width + 40, height: size.height)), with: .linearGradient(
                    Gradient(stops: [.init(color: .black, location: 0.46), .init(color: .clear, location: 0.66)]),
                    startPoint: .zero, endPoint: CGPoint(x: size.width, y: 0)))
                // a pane with another beside it ends veiled, so the two meet with no seam
                if originX + size.width < wide - 1 {
                    mask.fill(Path(CGRect(x: size.width - 16, y: header - Self.titleRow, width: 60, height: size.height)), with: .color(.black))
                }
            }
            veil.fill(Path(CGRect(origin: .zero, size: size)), with: .color(Color(hex: backdrop.veil(dark: dark)).opacity(dark ? 0.5 : 0.9)))
        }
    }
}

private extension Backdrop {
    func veil(dark: Bool) -> UInt32 {
        switch self {
        case .none: 0
        case .mesh: dark ? 0x06171D : 0xEEF9F8
        case .ridge: dark ? 0x0B1026 : 0xF1F5FC
        case .dawn: dark ? 0x1B0F26 : 0xFFF6EA
        }
    }
}

extension Backdrop {
    /// The colour of the empty-state drawings and their button, from the chosen picture; None keeps the accent colour.
    func tint(dark: Bool) -> Color {
        switch self {
        case .none: .accentColor
        case .mesh: Color(hex: dark ? 0x55C4CE : 0x0C7C87)
        case .ridge: Color(hex: dark ? 0x9AAEFF : 0x4A60C4)
        case .dawn: Color(hex: dark ? 0xFF9F7A : 0xC2532B)
        }
    }
}

/// Draws one picture. Shapes are measured in points from the trailing edge and from `foot`, the line the picture
/// stands on, so a wider pane shows more of the same picture, not a stretched one.
private struct Pen {
    var ctx: GraphicsContext
    let w: CGFloat, h: CGFloat, foot: CGFloat, dark: Bool
    /// The picture's height: the foot's, capped so a tall status bar does not stretch the shapes.
    var rise: CGFloat { min(foot, 116) }

    func sky(_ colors: [UInt32]) {
        ctx.fill(Path(CGRect(x: 0, y: 0, width: w, height: h)), with: .linearGradient(
            Gradient(colors: colors.map { Color(hex: $0) }), startPoint: .zero, endPoint: CGPoint(x: 0, y: foot)))
    }

    func disc(_ c: CGPoint, _ r: CGFloat) -> Path { Path(ellipseIn: CGRect(x: c.x - r, y: c.y - r, width: 2 * r, height: 2 * r)) }

    func glow(_ c: CGPoint, _ r: CGFloat, _ color: UInt32, _ opacity: Double) {
        let color = Color(hex: color)
        ctx.fill(disc(c, r), with: .radialGradient(Gradient(colors: [color.opacity(opacity), color.opacity(0)]), center: c, startRadius: 0, endRadius: r))
    }

    /// A fixed number from 0 to 1 for each seed and index.
    func noise(_ seed: Int, _ i: Int) -> CGFloat {
        let v = sin(Double(seed * 131 + i * 71) * 12.9898) * 43758.5453
        return CGFloat(v - v.rounded(.down))
    }

    // Layered mountains under a low sun or a moon, each peak lit on the side that faces it.
    func ridge() {
        sky(dark ? [0x070B1E, 0x141C44, 0x2A3468] : [0x7FAEEA, 0xB4D0F5, 0xE4EEFB])
        let sun = CGPoint(x: w - min(max(118, 0.3 * w), 200), y: foot - 0.58 * rise)
        glow(sun, 0.5 * rise, dark ? 0x3A4680 : 0xFFF4D6, dark ? 0.5 : 0.9)
        ctx.fill(disc(sun, 0.1 * rise), with: .color(Color(hex: dark ? 0x475182 : 0xFFFBEA)))
        if dark {
            for i in 0..<Int(w / 16) {
                let at = CGPoint(x: w * noise(5, i), y: 0.75 * foot * noise(6, i))
                ctx.fill(disc(at, 0.5 + 0.6 * noise(7, i)), with: .color(Color(hex: 0x475182).opacity(0.5 + 0.5 * noise(8, i))))
            }
        }
        range(step: 150, height: 0.78, seed: 11, body: dark ? 0x1E2856 : 0xA9C0EC, lit: dark ? 0x38457E : 0xF4F7FF)
        mist(dark ? 0x2A3468 : 0xE4EEFB, 0.55)
        range(step: 104, height: 0.52, seed: 23, body: dark ? 0x162048 : 0x8AA4DC, lit: dark ? 0x303E78 : 0xDCE6FA)
        mist(dark ? 0x2A3468 : 0xE4EEFB, 0.4)
        range(step: 70, height: 0.3, seed: 37, body: dark ? 0x0F1736 : 0x7F99D8, lit: dark ? 0x232F62 : 0xBDCDF2)
    }

    /// One range: peaks and saddles from the trailing edge leftwards, then the lit face of each peak.
    func range(step: CGFloat, height: CGFloat, seed: Int, body: UInt32, lit: UInt32) {
        var line: [CGPoint] = []
        var x = w + step * (0.1 + 0.3 * noise(seed, 99))
        var i = 0
        while x > -step {
            let up = i % 2 == 0 ? 0.6 + 0.4 * noise(seed, i) : 0.22 + 0.2 * noise(seed, i)
            line.append(CGPoint(x: x, y: foot - rise * height * up))
            x -= step * (0.36 + 0.28 * noise(seed + 1, i))
            i += 1
        }
        var shape = Path()
        shape.addLines([CGPoint(x: line[0].x, y: h)] + line + [CGPoint(x: line[line.count - 1].x, y: h)])
        ctx.fill(shape, with: .color(Color(hex: body)))
        for p in stride(from: 0, to: line.count - 1, by: 2) {
            let peak = line[p], saddle = line[p + 1]
            let low = peak.y + 0.8 * (saddle.y - peak.y)
            var face = Path()
            face.addLines([peak, CGPoint(x: peak.x + 0.8 * (saddle.x - peak.x), y: low), CGPoint(x: peak.x + 0.34 * (saddle.x - peak.x), y: low),
                           CGPoint(x: peak.x + 0.2 * (saddle.x - peak.x), y: peak.y + 0.45 * (saddle.y - peak.y))])
            face.closeSubpath()
            ctx.fill(face, with: .linearGradient(Gradient(colors: [Color(hex: lit), Color(hex: lit).opacity(0.15)]),
                                                 startPoint: peak, endPoint: CGPoint(x: peak.x, y: low)))
        }
    }

    func mist(_ color: UInt32, _ opacity: Double) {
        ctx.fill(Path(CGRect(x: 0, y: foot - 0.5 * rise, width: w, height: h)), with: .linearGradient(
            Gradient(colors: [Color(hex: color).opacity(0), Color(hex: color).opacity(opacity)]),
            startPoint: CGPoint(x: 0, y: foot - 0.5 * rise), endPoint: CGPoint(x: 0, y: foot)))
    }

    // A sun half over the horizon, its rings in the sky, bars of cloud across it and its light on the water.
    func dawn() {
        sky(dark ? [0x1B0F2E, 0x4A1D40, 0x74343C] : [0xF59E8B, 0xFAC09A, 0xFFE7BC])
        let horizon = foot - 0.34 * rise, r = 0.3 * rise
        let sun = CGPoint(x: w - min(max(104, 0.27 * w), 190), y: horizon)
        var above = ctx
        above.clip(to: Path(CGRect(x: 0, y: 0, width: w, height: horizon)))
        for (k, ring) in [3.4, 2.5, 1.7].enumerated() {
            above.fill(disc(sun, r * ring), with: .color(Color(hex: dark ? 0x943B28 : 0xFFF0C8).opacity(dark ? 0.2 + 0.08 * Double(k) : 0.22 + 0.1 * Double(k))))
        }
        above.fill(disc(sun, r), with: .linearGradient(Gradient(colors: [Color(hex: dark ? 0x943B28 : 0xFFFBEB), Color(hex: dark ? 0x8E3A2C : 0xFFE9A6)]),
                                                         startPoint: CGPoint(x: sun.x, y: sun.y - r), endPoint: sun))
        // bars of cloud from the trailing edge leftwards: distance, length, height above the horizon and thickness, in parts of the rise
        var far: CGFloat = 0.2
        var i = 0
        while far * rise < w {
            let long = 1.1 + 0.8 * noise(83, i)
            let box = CGRect(x: w - (far + long) * rise, y: horizon - (0.3 + 0.42 * noise(89, i)) * rise, width: long * rise, height: (0.05 + 0.02 * noise(97, i)) * rise)
            above.fill(Path(roundedRect: box, cornerRadius: box.height / 2),
                       with: .color(Color(hex: dark ? (i % 2 == 0 ? 0x6E2C48 : 0x7E3840) : (i % 2 == 0 ? 0xFFF3DC : 0xF7AE98)).opacity(dark ? 0.75 : 0.7)))
            far += 0.5 * long + 0.5 * noise(101, i)
            i += 1
        }
        ctx.fill(Path(CGRect(x: 0, y: horizon, width: w, height: h)), with: .linearGradient(
            Gradient(colors: [Color(hex: dark ? 0x5C2740 : 0xF8B79A), Color(hex: dark ? 0x2A1434 : 0xFFE3C2)]),
            startPoint: CGPoint(x: 0, y: horizon), endPoint: CGPoint(x: 0, y: foot)))
        for k in 0..<5 {
            let half = r * (1 - 0.16 * CGFloat(k)), y = horizon + (0.03 + 0.055 * CGFloat(k)) * rise
            ctx.fill(Path(roundedRect: CGRect(x: sun.x - half, y: y, width: 2 * half, height: 0.022 * rise), cornerRadius: 0.011 * rise),
                     with: .color(Color(hex: dark ? 0x943B28 : 0xFFF6DA).opacity(0.9 - 0.13 * Double(k))))
        }
    }

    // A net of nodes over two soft lights, some of its cells filled, one node the ◆ mark.
    func mesh() {
        sky(dark ? [0x031A22, 0x0A2F3A, 0x0E3F4A] : [0x6CCBD0, 0xA4E0E0, 0xD6F2F0])
        glow(CGPoint(x: w - 0.9 * rise, y: 0.1 * foot), 1.5 * rise, dark ? 0x14533A : 0xD3F5A6, dark ? 0.8 : 0.75)
        glow(CGPoint(x: w - 2.6 * rise, y: foot), 1.3 * rise, dark ? 0x0E4A66 : 0x58C2DC, dark ? 0.7 : 0.6)
        let cell: CGFloat = 46, cols = Int(w / cell) + 3, rows = Int(h / cell) + 2
        // the mark stands clear of the status bar's items and above the title row's buttons
        let mark = (c: 3, r: 1)
        func node(_ c: Int, _ r: Int) -> CGPoint {
            if (c, r) == mark { return CGPoint(x: w - min(128, 0.4 * w), y: max(16, foot - 46)) }
            return CGPoint(x: w + cell * 0.7 - cell * (CGFloat(c) + 0.7 * noise(41 + r, c)), y: cell * (CGFloat(r) - 0.35 + 0.7 * noise(53 + c, r)))
        }
        let ink = Color(hex: dark ? 0x255C68 : 0xFFFFFF)
        var lines = Path()
        for c in 0..<cols {
            for r in 0..<rows {
                let a = node(c, r), right = node(c + 1, r), down = node(c, r + 1), across = node(c + 1, r + 1)
                for b in [right, down] + (noise(61 + r, c) > 0.45 ? [across] : []) {
                    lines.move(to: a)
                    lines.addLine(to: b)
                }
                if noise(67 + c, r) > 0.62 {
                    var face = Path()
                    face.addLines([a, right, across])
                    face.closeSubpath()
                    ctx.fill(face, with: .color(ink.opacity(dark ? 0.16 : 0.22)))
                }
            }
        }
        ctx.stroke(lines, with: .color(ink.opacity(dark ? 0.7 : 0.75)), lineWidth: 1)
        for c in 0..<cols {
            for r in 0..<rows where (c, r) != mark {
                let big = noise(71 + r, c) > 0.78, at = node(c, r)
                if big { ctx.fill(disc(at, 7), with: .color(ink.opacity(dark ? 0.3 : 0.35))) }
                ctx.fill(disc(at, big ? 3.5 : 2), with: .color(ink))
            }
        }
        ctx.fill(disc(node(mark.c, mark.r), 13), with: .color(ink.opacity(dark ? 0.3 : 0.35)))
        ctx.fill(Path.diamond(at: node(mark.c, mark.r), radius: 8), with: .color(ink))
    }
}

/// The choices as pictures, in one row.
struct BackdropPicker: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("Background")
            HStack(spacing: 8) { ForEach(Backdrop.allCases, content: swatch) }
        }
    }

    private func swatch(_ b: Backdrop) -> some View {
        let chosen = model.display.backdrop == b, shape = RoundedRectangle(cornerRadius: 12)
        return Button { model.display.backdrop = b } label: {
            VStack(spacing: 4) {
                BackdropArt(backdrop: b)
                    .frame(height: 60)
                    .clipShape(shape)
                    .overlay { shape.strokeBorder(chosen ? Color.accentColor : Color.secondary.opacity(0.4), lineWidth: chosen ? 2 : 1) }
                    .overlay(alignment: .bottomTrailing) {
                        if chosen { Image(systemName: "checkmark.circle.fill").foregroundStyle(.white, Color.accentColor).padding(4) }
                    }
                Text(b.label).font(.caption).lineLimit(1).minimumScaleFactor(0.5)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(b.label) background")
        .accessibilityAddTraits(chosen ? .isSelected : [])
        .accessibilityIdentifier("settings.backdrop.\(b.rawValue)")
    }
}

extension Path {
    /// The ◆ mark.
    static func diamond(at c: CGPoint, radius r: CGFloat) -> Path {
        Path { p in
            p.addLines([CGPoint(x: c.x, y: c.y - r), CGPoint(x: c.x + r, y: c.y), CGPoint(x: c.x, y: c.y + r), CGPoint(x: c.x - r, y: c.y)])
            p.closeSubpath()
        }
    }
}

private extension Color {
    init(hex: UInt32) {
        self.init(red: Double(hex >> 16 & 0xFF) / 255, green: Double(hex >> 8 & 0xFF) / 255, blue: Double(hex & 0xFF) / 255)
    }
}
#endif
