#if os(iOS) && canImport(SwiftUI)
import SwiftUI
import UIKit
import UniformTypeIdentifiers
import OperatorCore

/// A multi-line text box whose Paste attaches the clipboard's images to `images`, as the page's composer does; text pastes
/// as text. It takes the keyboard when it appears and grows from `lines.lowerBound` to `lines.upperBound` lines.
struct PasteTextView: UIViewRepresentable {
    let placeholder: String
    @Binding var text: String
    @Binding var images: [ImageAttachment]
    @Binding var imageError: String?
    let identifier: String
    var lines: ClosedRange<Int> = 1...6

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIView(context: Context) -> PastingTextView {
        let v = PastingTextView()
        v.font = .preferredFont(forTextStyle: .body)
        v.adjustsFontForContentSizeCategory = true
        v.backgroundColor = .clear
        v.textContainerInset = .zero
        v.textContainer.lineFragmentPadding = 0
        v.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        v.delegate = context.coordinator
        v.accessibilityIdentifier = identifier
        v.placeholder.text = placeholder
        v.pasteImages = { [weak coordinator = context.coordinator] in coordinator?.pasteImages() }
        v.text = text
        v.placeholder.isHidden = !text.isEmpty
        return v
    }

    func updateUIView(_ v: PastingTextView, context: Context) {
        context.coordinator.parent = self
        if v.text != text { v.text = text }
        v.placeholder.isHidden = !text.isEmpty
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView v: PastingTextView, context: Context) -> CGSize? {
        guard let width = proposal.width, width.isFinite, width > 0 else { return nil }
        let line = v.font?.lineHeight ?? UIFont.preferredFont(forTextStyle: .body).lineHeight
        let fit = v.sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude)).height
        let height = min(max(fit, line * CGFloat(lines.lowerBound)), line * CGFloat(lines.upperBound))
        return CGSize(width: width, height: ceil(height))
    }

    @MainActor
    final class Coordinator: NSObject, UITextViewDelegate {
        var parent: PasteTextView

        init(_ parent: PasteTextView) { self.parent = parent }

        func textViewDidChange(_ v: UITextView) {
            parent.text = v.text
            (v as? PastingTextView)?.placeholder.isHidden = !v.text.isEmpty
        }

        /// Adds the clipboard's images, each fitted to what is left of the byte cap.
        func pasteImages() {
            var images = parent.images
            parent.imageError = nil
            for data in PastedImage.read(UIPasteboard.general) {
                guard images.count < ImageAttachment.maxCount else {
                    parent.imageError = ImageAttachment.ValidationError
                        .tooMany(count: images.count + 1, max: ImageAttachment.maxCount).localizedDescription
                    break
                }
                let left = ImageAttachment.maxTotalBytes - images.reduce(0) { $0 + $1.data.count }
                guard let fitted = PastedImage.fit(data, budget: left) else {
                    parent.imageError = "The pasted image does not fit in what is left of the 700 KiB cap."
                    break
                }
                let ext = ImageAttachment.detectMIME(fitted).map { String($0.dropFirst("image/".count)) } ?? "jpeg"
                images.append(ImageAttachment(name: "pasted-\(images.count + 1).\(ext == "jpeg" ? "jpg" : ext)", data: fitted))
            }
            parent.images = images
        }
    }
}

/// The text view behind `PasteTextView`: Paste prefers the clipboard's images, and its placeholder shows while it is empty.
final class PastingTextView: UITextView {
    let placeholder = UILabel()
    var pasteImages: (() -> Void)?

    override init(frame: CGRect, textContainer: NSTextContainer?) {
        super.init(frame: frame, textContainer: textContainer)
        placeholder.textColor = .placeholderText
        placeholder.font = .preferredFont(forTextStyle: .body)
        placeholder.adjustsFontForContentSizeCategory = true
        placeholder.isAccessibilityElement = false
        placeholder.translatesAutoresizingMaskIntoConstraints = false
        addSubview(placeholder)
        NSLayoutConstraint.activate([
            placeholder.leadingAnchor.constraint(equalTo: leadingAnchor),
            placeholder.topAnchor.constraint(equalTo: topAnchor),
        ])
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) is not used") }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        guard window != nil else { return }
        Task { @MainActor [weak self] in self?.becomeFirstResponder() }
    }

    override func canPerformAction(_ action: Selector, withSender sender: Any?) -> Bool {
        if action == #selector(paste(_:)) { return UIPasteboard.general.hasImages || UIPasteboard.general.hasStrings }
        return super.canPerformAction(action, withSender: sender)
    }

    override func paste(_ sender: Any?) {
        guard UIPasteboard.general.hasImages, let pasteImages else { return super.paste(sender) }
        pasteImages()
    }
}

/// Reading images off the clipboard and fitting them to the send cap.
enum PastedImage {
    /// The node's image types, as the clipboard names them.
    private static let types = [UTType.png, .jpeg, .gif, .webP].map(\.identifier)

    /// Each clipboard item's image: its own bytes in a type the node takes, else the image encoded as PNG.
    static func read(_ board: UIPasteboard) -> [Data] {
        board.items.compactMap { item in
            for t in types { if let d = item[t] as? Data, ImageAttachment.detectMIME(d) != nil { return d } }
            for v in item.values {
                if let img = v as? UIImage { return img.pngData() }
                if let d = v as? Data, ImageAttachment.detectMIME(d) == nil, let img = UIImage(data: d) { return img.pngData() }
            }
            return nil
        }
    }

    /// `data` itself when it fits in `budget` bytes; else a JPEG on white, its long edge at most 1568 px and stepped down
    /// by a quarter at a time to 400 px, at falling quality until it fits. Nil when nothing fits.
    static func fit(_ data: Data, budget: Int) -> Data? {
        if data.count <= budget, ImageAttachment.detectMIME(data) != nil { return data }
        guard budget > 0, let image = UIImage(data: data), image.size.width > 0, image.size.height > 0 else { return nil }
        var edge = min(1568, max(image.size.width, image.size.height))
        while edge >= 400 {
            let scale = edge / max(image.size.width, image.size.height)
            let size = CGSize(width: (image.size.width * scale).rounded(), height: (image.size.height * scale).rounded())
            let format = UIGraphicsImageRendererFormat()
            format.scale = 1
            format.opaque = true
            let flat = UIGraphicsImageRenderer(size: size, format: format).image { ctx in
                UIColor.white.setFill()
                ctx.fill(CGRect(origin: .zero, size: size))
                image.draw(in: CGRect(origin: .zero, size: size))
            }
            for q in [0.85, 0.7, 0.55] as [CGFloat] {
                if let jpeg = flat.jpegData(compressionQuality: q), jpeg.count <= budget { return jpeg }
            }
            edge *= 0.75
        }
        return nil
    }
}

/// The images attached to a message not yet sent: a thumbnail each with ✕ to remove it, and why the last paste failed.
struct ImageAttachmentStrip: View {
    @Binding var images: [ImageAttachment]
    let error: String?
    /// `compose` or `reply`: the prefix of the remove buttons' identifier.
    let scope: String

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if !images.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(images) { img in
                            ImageThumb(image: UIImage(data: img.data))
                                .overlay(alignment: .topTrailing) {
                                    Button { images.removeAll { $0.id == img.id } } label: {
                                        Text("✕").font(.caption.bold()).foregroundStyle(.white)
                                            .frame(width: 22, height: 22).background(Circle().fill(.black.opacity(0.6)))
                                    }
                                    .buttonStyle(.plain)
                                    .padding(3)
                                    .accessibilityLabel("Remove \(img.name)")
                                    .accessibilityIdentifier("\(scope).removeImage")
                                }
                        }
                    }
                }
            }
            if let error { Text(error).font(.footnote).foregroundStyle(.red) }
        }
    }
}

/// The images a transcript entry carries, read from the node (or memory) one at a time.
struct EntryImagesView: View {
    let ref: SessionRef
    let images: [ImageInfo]

    var body: some View {
        HStack(spacing: 8) {
            ForEach(images) { StoredImageThumb(ref: ref, info: $0) }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// The images of a send still in flight, from their own bytes.
struct PendingImagesView: View {
    let images: [ImageAttachment]

    var body: some View {
        HStack(spacing: 8) {
            ForEach(images) { ImageThumb(image: UIImage(data: $0.data)) }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

private struct StoredImageThumb: View {
    @Environment(AppModel.self) private var model
    let ref: SessionRef
    let info: ImageInfo
    @State private var image: UIImage?

    var body: some View {
        ImageThumb(image: image)
            .accessibilityLabel(info.name)
            .task(id: info.id) {
                if let d = try? await model.store.image(ref, id: info.id) { image = UIImage(data: d.data) }
            }
    }
}

private struct ImageThumb: View {
    let image: UIImage?

    var body: some View {
        Group {
            if let image {
                Image(uiImage: image).resizable().scaledToFill()
            } else {
                Image(systemName: "photo").foregroundStyle(.secondary)
            }
        }
        .frame(width: 72, height: 72)
        .background(.quaternary)
        .clipShape(RoundedRectangle(cornerRadius: 10))
        .accessibilityElement()
        .accessibilityAddTraits(.isImage)
    }
}
#endif
