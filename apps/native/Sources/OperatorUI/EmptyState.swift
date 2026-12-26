#if os(iOS) && canImport(SwiftUI)
import SwiftUI
import OperatorCore

enum EmptyArt { case cards, mesh }

/// What a screen with nothing to list shows: a small drawing, a title and one line. The drawing makes way for text at accessibility sizes.
struct EmptyState: View {
    @Environment(AppModel.self) private var model
    @Environment(\.colorScheme) private var scheme
    @Environment(\.dynamicTypeSize) private var typeSize
    let art: EmptyArt
    let title: String
    let message: String
    /// Shows a New Post button when set.
    var newPost: (() -> Void)?

    /// The chosen backdrop's colour, so the drawing and the button belong to the picture above them.
    private var tint: Color { model.display.backdrop.tint(dark: scheme == .dark) }

    var body: some View {
        VStack(spacing: 8) {
            if !typeSize.isAccessibilitySize { drawing.frame(width: 120, height: 96).accessibilityHidden(true) }
            Text(title).font(.title3.weight(.semibold))
            Text(message).font(.subheadline).foregroundStyle(.secondary)
            if let newPost {
                Button(action: newPost) { Text("New Post").frame(minWidth: 88, minHeight: 44).contentShape(Rectangle()) }
                    .buttonStyle(.plain)
                    .foregroundStyle(tint)
            }
        }
        .multilineTextAlignment(.center)
        .frame(maxWidth: 320)
        .frame(maxWidth: .infinity)
        .padding(.vertical, 24)
        .accessibilityElement(children: .contain)
    }

    @ViewBuilder private var drawing: some View {
        switch art {
        case .cards:
            ZStack {
                RoundedRectangle(cornerRadius: 12).fill(tint.opacity(0.35)).frame(width: 76, height: 56)
                    .rotationEffect(.degrees(-8)).offset(x: -12, y: -10)
                RoundedRectangle(cornerRadius: 12).fill(Color(.systemBackground)).frame(width: 76, height: 56)
                    .overlay { RoundedRectangle(cornerRadius: 12).strokeBorder(tint, lineWidth: 2) }
                    .overlay {
                        HStack(spacing: 8) {
                            Path.diamond(at: CGPoint(x: 9, y: 9), radius: 9).fill(tint).frame(width: 18, height: 18)
                            VStack(alignment: .leading, spacing: 6) {
                                Capsule().frame(width: 28, height: 4)
                                Capsule().frame(width: 18, height: 4)
                            }
                            .foregroundStyle(tint.opacity(0.35))
                        }
                    }
                    .offset(x: 10, y: 10)
            }
        case .mesh:
            Canvas { ctx, _ in
                let top = CGPoint(x: 60, y: 18), left = CGPoint(x: 24, y: 76), right = CGPoint(x: 96, y: 76)
                var lines = Path()
                lines.addLines([top, left, right])
                lines.closeSubpath()
                ctx.stroke(lines, with: .color(tint.opacity(0.35)), lineWidth: 2)
                for c in [left, right] { ctx.fill(Path(ellipseIn: CGRect(x: c.x - 9, y: c.y - 9, width: 18, height: 18)), with: .color(tint)) }
                ctx.fill(.diamond(at: top, radius: 13), with: .color(tint))
            }
        }
    }
}
#endif
