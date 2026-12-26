#if canImport(SwiftUI)
import SwiftUI
import OperatorCore

/// How the presence is drawn; Voice Mode reads it from `voice.presence`.
enum VoicePresenceStyle: String, CaseIterable, Identifiable {
    case pip, mercury, loom, firefly, braun

    var id: String { rawValue }
    var title: String { rawValue.capitalized }
}

/// Voice Mode's companion: one state at a time, and the mic level while listening.
struct PresenceView: View {
    var state: VoicePresenceState
    var level: Double
    var style: VoicePresenceStyle = .pip
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        TimelineView(.animation(paused: reduceMotion)) { timeline in
            Canvas { ctx, size in
                // Reduce Motion freezes the clock: nothing orbits, flocks or sweeps, and the state shows in colour and shape.
                let t = reduceMotion ? 0 : timeline.date.timeIntervalSinceReferenceDate
                switch style {
                case .pip: Pip.draw(&ctx, size, state, level, t)
                case .mercury: Mercury.draw(&ctx, size, state, level, t)
                case .loom: Loom.draw(&ctx, size, state, level, t)
                case .firefly: Firefly.draw(&ctx, size, state, level, t)
                case .braun: Braun.draw(&ctx, size, state, level, t)
                }
            }
        }
        .overlay(alignment: .bottom) {
            if reduceMotion { Text(state.rawValue.capitalized).font(.caption.weight(.semibold)).foregroundStyle(Pip.color(state)) }
        }
        .aspectRatio(1.4, contentMode: .fit)
        .accessibilityElement()
        .accessibilityLabel("Assistant is \(state.rawValue)")
    }
}

/// An obsidian glass capsule with two eyes that blink and look around, and a mouth that moves while it speaks.
enum Pip {
    static func draw(_ ctx: inout GraphicsContext, _ size: CGSize, _ state: VoicePresenceState, _ level: Double, _ t: TimeInterval) {
        let w = min(size.width, size.height * 1.4) * 0.68, h = w / 1.4
        let center = CGPoint(x: size.width / 2, y: size.height / 2)
        let tint = color(state)
        let lift = state == .listening ? min(max(level, 0), 1) : 0
        let breathe = sin(t * 1.6) * 0.012

        // Tilt: a slow sway, more while it thinks, a lean while it waits for a yes or no.
        let sway = sin(t * 0.7) * 0.03 * (state == .asleep ? 0.3 : 1)
        let lean: Double = state == .confirm ? 0.12 : state == .thinking ? sin(t * 2.2) * 0.05 : 0
        ctx.translateBy(x: center.x, y: center.y)
        ctx.rotate(by: .radians(sway + lean))
        ctx.scaleBy(x: 1 + breathe + lift * 0.06, y: 1 - breathe + lift * 0.06)

        let body = Path(roundedRect: CGRect(x: -w / 2, y: -h / 2, width: w, height: h), cornerRadius: h / 2)
        ctx.drawLayer { glow in
            glow.addFilter(.shadow(color: tint.opacity(0.35 + lift * 0.5), radius: min(14 + lift * 26, h * 0.16)))
            glow.fill(body, with: .linearGradient(Gradient(colors: [Color(white: 0.16), Color(white: 0.03)]),
                                                  startPoint: CGPoint(x: 0, y: -h / 2), endPoint: CGPoint(x: 0, y: h / 2)))
        }
        ctx.stroke(body, with: .color(tint.opacity(0.55)), lineWidth: 2)
        let sheen = Path(roundedRect: CGRect(x: -w * 0.4, y: -h * 0.44, width: w * 0.8, height: h * 0.22), cornerRadius: h * 0.11)
        ctx.fill(sheen, with: .color(.white.opacity(0.08)))

        // Gaze drifts; it looks down while thinking and up at the screen for tools.
        var gx = sin(t * 0.9) * 0.35 + sin(t * 2.3) * 0.1
        var gy = cos(t * 0.6) * 0.2
        switch state {
        case .thinking: gy = 0.5; gx = sin(t * 1.4) * 0.5
        case .tools, .delegating: gy = -0.4; gx = sin(t * 3) * 0.6
        case .confirm: gx = 0; gy = 0
        case .speaking, .listening: gx *= 0.3
        default: break
        }
        let eyeW = w * 0.12, eyeH = h * 0.34
        let open = state == .asleep ? 0.35 : eyeOpenness(t, blinking: state != .confirm)
        for side in [-1.0, 1.0] {
            let ex = side * w * 0.2 + gx * eyeW * 0.5
            let ey = -h * 0.06 + gy * eyeH * 0.2
            let rect = CGRect(x: ex - eyeW / 2, y: ey - eyeH * open / 2, width: eyeW, height: max(eyeH * open, 3))
            ctx.fill(Path(ellipseIn: rect), with: .color(tint))
        }
        if state == .asleep {
            // Half-lids over the eyes.
            for side in [-1.0, 1.0] {
                let lid = CGRect(x: side * w * 0.2 - eyeW * 0.7, y: -h * 0.06 - eyeH / 2 - 2, width: eyeW * 1.4, height: eyeH * 0.5)
                ctx.fill(Path(lid), with: .color(Color(white: 0.06)))
            }
        }

        // Mouth: flaps with the speech, a flat line otherwise, a small smile while listening.
        let my = h * 0.26
        var mouth = Path()
        if state == .speaking {
            let flap = abs(sin(t * 11) * sin(t * 4.3)) * h * 0.14 + 2
            mouth.addEllipse(in: CGRect(x: -w * 0.05, y: my - flap / 2, width: w * 0.1, height: flap))
            ctx.fill(mouth, with: .color(tint))
        } else {
            let curve = state == .listening ? h * 0.04 + lift * h * 0.06 : 0
            mouth.move(to: CGPoint(x: -w * 0.05, y: my))
            mouth.addQuadCurve(to: CGPoint(x: w * 0.05, y: my), control: CGPoint(x: 0, y: my + curve * 2))
            ctx.stroke(mouth, with: .color(tint.opacity(0.9)), style: StrokeStyle(lineWidth: 3, lineCap: .round))
        }
    }

    /// 1 is open, 0 shut: a quick blink every few seconds, on a slightly different beat for each cycle.
    static func eyeOpenness(_ t: TimeInterval, blinking: Bool) -> Double {
        guard blinking else { return 1 }
        let period = 3.6, phase = t.truncatingRemainder(dividingBy: period)
        let cycle = Int(t / period)
        let at = 2.4 + Double(cycle % 3) * 0.4
        let d = abs(phase - at)
        return d < 0.09 ? max(0.08, d / 0.09) : 1
    }

    nonisolated static func color(_ s: VoicePresenceState) -> Color {
        switch s {
        case .idle: return Color(red: 0.55, green: 0.8, blue: 1)
        case .listening: return Color(red: 0.4, green: 0.95, blue: 0.75)
        case .thinking: return Color(red: 0.7, green: 0.6, blue: 1)
        case .tools: return Color(red: 1, green: 0.75, blue: 0.35)
        case .delegating: return Color(red: 1, green: 0.55, blue: 0.4)
        case .speaking: return Color(red: 0.5, green: 0.85, blue: 1)
        case .confirm: return Color(red: 1, green: 0.85, blue: 0.3)
        case .asleep: return Color(white: 0.5)
        }
    }
}

/// A steady pseudo-random number in 0..<1 for particle `i` and purpose `k`.
private func noise(_ i: Int, _ k: Int) -> Double {
    let v = sin(Double(i) * 12.9898 + Double(k) * 78.233) * 43758.5453
    return v - v.rounded(.down)
}

private func clamp(_ v: Double) -> Double { min(max(v, 0), 1) }

private func dot(_ ctx: inout GraphicsContext, _ p: CGPoint, _ r: Double, _ c: Color) {
    ctx.fill(Path(ellipseIn: CGRect(x: p.x - r, y: p.y - r, width: r * 2, height: r * 2)), with: .color(c))
}

/// Liquid ferrofluid: spikes toward the voice, droplets while it works, amber crystal on a question.
private enum Mercury {
    static func draw(_ ctx: inout GraphicsContext, _ size: CGSize, _ state: VoicePresenceState, _ level: Double, _ t: TimeInterval) {
        let c = CGPoint(x: size.width / 2, y: size.height / 2)
        let base = min(size.width, size.height) * (state == .asleep ? 0.22 : 0.3)
        let tint = Pip.color(state)
        let voice = state == .listening ? clamp(level) : state == .speaking ? 0.5 + 0.5 * abs(sin(t * 7)) : 0
        let n = 72
        var body = Path()
        for i in 0...n {
            let a = Double(i % n) / Double(n) * 2 * .pi
            var r = base * (1 + 0.05 * sin(a * 3 + t * 1.3) + (state == .thinking ? 0.08 * sin(a * 5 - t * 2.5) : 0))
            let spike = pow(max(0, sin(a * 9 + t * 2)), 6) * voice
            r += base * 0.55 * spike
            if state == .confirm { r = base * (1 + 0.12 * (i % 9 < 4 ? 1 : -0.3)) } // faceted
            let p = CGPoint(x: c.x + cos(a) * r, y: c.y + sin(a) * r)
            if i == 0 { body.move(to: p) } else { body.addLine(to: p) }
        }
        body.closeSubpath()
        let metal: [Color] = state == .confirm ? [Color(red: 1, green: 0.9, blue: 0.5), Color(red: 0.6, green: 0.4, blue: 0.05)]
            : [Color(white: 0.92), Color(white: 0.35), Color(white: 0.08)]
        ctx.drawLayer { g in
            g.addFilter(.shadow(color: tint.opacity(0.5), radius: 16))
            g.fill(body, with: .radialGradient(Gradient(colors: metal), center: CGPoint(x: c.x - base * 0.3, y: c.y - base * 0.4),
                                               startRadius: 0, endRadius: base * 1.6))
        }
        ctx.stroke(body, with: .color(tint.opacity(0.6)), lineWidth: 1.5)
        ctx.fill(Path(ellipseIn: CGRect(x: c.x - base * 0.5, y: c.y - base * 0.65, width: base * 0.55, height: base * 0.25)),
                 with: .color(.white.opacity(state == .asleep ? 0.12 : 0.45)))
        if state == .tools || state == .delegating {
            for i in 0..<5 {
                let a = Double(i) / 5 * 2 * .pi + t * (state == .tools ? 1.6 : 0.9)
                let up = state == .delegating ? -base * 0.5 * (Double(i) / 5) : 0
                dot(&ctx, CGPoint(x: c.x + cos(a) * base * 1.45, y: c.y + sin(a) * base * 1.15 + up), base * 0.11, tint)
            }
        }
    }
}

/// Aurora silk ribbons: they braid while it thinks and a thread pulses upward while it delegates.
private enum Loom {
    static func draw(_ ctx: inout GraphicsContext, _ size: CGSize, _ state: VoicePresenceState, _ level: Double, _ t: TimeInterval) {
        let tint = Pip.color(state)
        let voice = state == .listening ? clamp(level) : state == .speaking ? 0.4 + 0.4 * abs(sin(t * 5)) : 0
        let amp: Double
        switch state {
        case .asleep: amp = 0.02
        case .idle: amp = 0.08
        case .thinking: amp = 0.1
        case .confirm: amp = 0.05
        case .tools, .delegating: amp = 0.2
        default: amp = 0.1 + voice * 0.35
        }
        let speed = state == .tools ? 2.4 : state == .thinking ? 1.8 : 0.9
        let ribbons = 5
        for k in 0..<ribbons {
            // Thinking pulls the phases together so the ribbons braid.
            let spread = state == .thinking ? 0.25 : 1
            let phase = Double(k) * 0.9 * spread
            var p = Path()
            let steps = 60
            for i in 0...steps {
                let x = Double(i) / Double(steps)
                let env = sin(x * .pi)
                let y = 0.5 + amp * env * sin(x * 6 + phase + t * speed) + (Double(k) - 2) * 0.05 * (state == .thinking ? 0.3 : 1)
                let pt = CGPoint(x: x * size.width, y: y * size.height)
                if i == 0 { p.move(to: pt) } else { p.addLine(to: pt) }
            }
            let hue = Color(hue: fmod(0.45 + Double(k) * 0.07, 1), saturation: 0.6, brightness: 0.95)
            let col = state == .confirm || state == .asleep ? tint : hue
            ctx.stroke(p, with: .color(col.opacity(state == .asleep ? 0.2 : 0.5)), style: StrokeStyle(lineWidth: size.height * 0.07, lineCap: .round))
        }
        if state == .delegating {
            let x = size.width / 2
            ctx.stroke(Path { $0.move(to: CGPoint(x: x, y: size.height)); $0.addLine(to: CGPoint(x: x, y: 0)) },
                       with: .color(tint.opacity(0.35)), lineWidth: 2)
            let y = size.height * (1 - fmod(t * 0.6, 1))
            dot(&ctx, CGPoint(x: x, y: y), 5, tint)
        }
    }
}

/// A swarm of bioluminescent particles: a calm drift, an audio-reactive ring, a spiral, a scout cluster.
private enum Firefly {
    static func draw(_ ctx: inout GraphicsContext, _ size: CGSize, _ state: VoicePresenceState, _ level: Double, _ t: TimeInterval) {
        let c = CGPoint(x: size.width / 2, y: size.height / 2)
        let R = min(size.width, size.height) * 0.42
        let tint = Pip.color(state)
        let voice = state == .listening ? clamp(level) : state == .speaking ? 0.5 + 0.5 * abs(sin(t * 6)) : 0
        let n = 85
        for i in 0..<n {
            let f = Double(i) / Double(n)
            let a0 = f * 2 * .pi
            var p: CGPoint
            switch state {
            case .listening, .speaking:
                let r = R * (0.62 + voice * 0.3 * (0.6 + 0.4 * sin(Double(i) * 0.7 + t * 4)))
                let a = a0 + t * 0.3
                p = CGPoint(x: c.x + cos(a) * r, y: c.y + sin(a) * r)
            case .confirm:
                let a = a0
                p = CGPoint(x: c.x + cos(a) * R * 0.6, y: c.y + sin(a) * R * 0.6)
            case .tools:
                let a = a0 * 3 + t * 1.5, r = R * (0.15 + 0.85 * f)
                p = CGPoint(x: c.x + cos(a) * r, y: c.y + sin(a) * r)
            case .thinking:
                let a = a0 + t * 2.4 * (1 + f), r = R * (0.2 + 0.2 * noise(i, 1))
                p = CGPoint(x: c.x + cos(a) * r, y: c.y + sin(a) * r)
            case .delegating where i < 14:
                let rise = fmod(t * 0.5 + noise(i, 4), 1)
                p = CGPoint(x: c.x + (noise(i, 2) - 0.5) * R * 0.4, y: c.y + R * 0.2 - rise * R * 1.3)
            case .asleep:
                p = CGPoint(x: c.x + (noise(i, 2) - 0.5) * R * 1.6, y: c.y + R * (0.5 + 0.3 * noise(i, 3)))
            default:
                let r = R * (0.2 + 0.8 * noise(i, 1))
                let a = a0 + sin(t * 0.4 + noise(i, 5) * 6) * 0.6
                p = CGPoint(x: c.x + cos(a) * r + sin(t * 0.7 + Double(i)) * 6, y: c.y + sin(a) * r * 0.7 + cos(t * 0.5 + Double(i)) * 6)
            }
            let twinkle = state == .asleep ? 0.25 : 0.55 + 0.45 * sin(t * 2 + Double(i))
            dot(&ctx, p, 7, tint.opacity(0.12 * twinkle))
            dot(&ctx, p, 2.4, tint.opacity(twinkle))
        }
    }
}

/// A tactile dial: an 11 × 11 micro-LED matrix inside a circle, with VU meters, a radar sweep and an amber lamp.
private enum Braun {
    static func draw(_ ctx: inout GraphicsContext, _ size: CGSize, _ state: VoicePresenceState, _ level: Double, _ t: TimeInterval) {
        let c = CGPoint(x: size.width / 2, y: size.height / 2)
        let R = min(size.width, size.height) * 0.46
        let tint = Pip.color(state)
        ctx.fill(Path(ellipseIn: CGRect(x: c.x - R, y: c.y - R, width: R * 2, height: R * 2)), with: .color(Color(white: 0.07)))
        ctx.stroke(Path(ellipseIn: CGRect(x: c.x - R, y: c.y - R, width: R * 2, height: R * 2)), with: .color(Color(white: 0.4)), lineWidth: 3)
        let grid = 11, pitch = R * 1.7 / Double(grid - 1)
        let voice = state == .listening ? clamp(level) : state == .speaking ? 0.5 + 0.5 * abs(sin(t * 6)) : 0
        let sweep = fmod(t * 2.2, 2 * .pi)
        for row in 0..<grid {
            for col in 0..<grid {
                let x = Double(col - 5), y = Double(row - 5)
                guard hypot(x, y) <= 5.4 else { continue }
                var lit = 0.0
                switch state {
                case .listening, .speaking:
                    // Each column is a springy meter that rises from the bottom.
                    let h = voice * (0.4 + 0.6 * abs(sin(t * 5 + Double(col) * 1.3))) * Double(grid)
                    lit = Double(grid - row) <= h ? 1 : 0.06
                case .thinking:
                    var d = atan2(y, x) - sweep
                    d = d - (2 * .pi) * (d / (2 * .pi)).rounded(.down)
                    lit = max(0.06, 1 - d / 1.6)
                case .tools:
                    lit = (col + row + Int(t * 8)) % 4 == 0 ? 1 : 0.06
                case .delegating:
                    lit = (row + Int(t * 6)) % 5 == 0 && abs(col - 5) < 2 ? 1 : 0.06
                case .confirm:
                    lit = hypot(x, y) < 2.2 ? 1 : 0.05
                case .asleep:
                    lit = row == 5 && col == 5 ? 0.3 : 0.03
                case .idle:
                    lit = hypot(x, y) < 1.2 ? 0.4 + 0.3 * sin(t * 1.5) : 0.05
                }
                let p = CGPoint(x: c.x + x * pitch, y: c.y + y * pitch)
                dot(&ctx, p, pitch * 0.34, tint.opacity(lit))
            }
        }
    }
}
#endif
