#if os(iOS) && canImport(SwiftUI)
import SwiftUI
import OperatorCore

extension Notification.Name {
    /// The owner tapped the flag or shook the device.
    static let reportRequested = Notification.Name("op.reportRequested")
}

extension UIWindow {
    open override func motionEnded(_ motion: UIEvent.EventSubtype, with event: UIEvent?) {
        if motion == .motionShake { NotificationCenter.default.post(name: .reportRequested, object: nil) }
        super.motionEnded(motion, with: event)
    }
}

/// Pictures the key window, then presents the report over whatever is on top, sheets included.
@MainActor enum ReportPresenter {
    /// The screen the report names; the native shell keeps it current.
    static var screen = "web"
    private static weak var form: UIViewController?

    static func open(_ model: AppModel) {
        guard form?.presentingViewController == nil, !(model.needsLock && !model.lock.isUnlocked),
              let window = UIApplication.shared.connectedScenes.compactMap({ ($0 as? UIWindowScene)?.keyWindow }).first,
              var top = window.rootViewController else { return }
        while let next = top.presentedViewController, !next.isBeingDismissed { top = next }
        let host = UIHostingController(rootView: ReportView(model: model, picture: picture(of: window), screen: screen))
        host.sheetPresentationController?.detents = [.medium(), .large()]
        if #available(iOS 26, *) { host.view.backgroundColor = .clear } // the sheet's own glass shows
        form = host
        top.present(host, animated: true)
    }

    static func dismiss() { form?.dismiss(animated: true) }

    private static func picture(of window: UIWindow) -> Data? {
        var drawn = false
        let image = UIGraphicsImageRenderer(bounds: window.bounds).image { _ in
            drawn = window.drawHierarchy(in: window.bounds, afterScreenUpdates: false)
        }
        guard drawn, let jpeg = image.jpegData(compressionQuality: 0.85) else { return nil }
        return PastedImage.fit(jpeg, budget: ImageAttachment.maxTotalBytes)
    }
}

/// The report form: the note, then the picture. It stays until the node takes the report.
private struct ReportView: View {
    let model: AppModel
    let picture: Data?
    let screen: String
    @AppStorage(Prefs.appearanceKey) private var appearance = Appearance.system
    @State private var note = ""
    @State private var error: String?
    @State private var sending = false

    var body: some View {
        VStack(spacing: 12) {
            HStack {
                Button("Cancel") { ReportPresenter.dismiss() }
                Spacer()
                Text("Report a problem").font(.headline)
                Spacer()
                Button(sending ? "Sending…" : "Send", action: send).buttonStyle(.borderedProminent).disabled(sending)
            }
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    TextField("What went wrong?", text: $note, axis: .vertical)
                        .lineLimit(3...8)
                        .textFieldStyle(.roundedBorder)
                        .accessibilityIdentifier("report.note")
                    if let error {
                        Text(error).font(.footnote).foregroundStyle(.red).accessibilityIdentifier("report.error")
                    }
                    if let image = picture.flatMap(UIImage.init(data:)) {
                        Image(uiImage: image).resizable().scaledToFit()
                            .overlay { Rectangle().stroke(Color(.separator)) }
                            .frame(maxWidth: .infinity, maxHeight: 240)
                            .accessibilityLabel("Picture of the screen")
                            .accessibilityIdentifier("report.picture")
                    } else {
                        Text("No picture could be taken.").foregroundStyle(.secondary)
                    }
                }
            }
        }
        .padding()
        .preferredColorScheme(appearance.scheme)
    }

    private func send() {
        sending = true
        error = nil
        let text = Trail.shared.report(note: note, screen: screen, app: "ios \(About.version) \(About.build)")
        let images = picture.map { [ImageAttachment(name: "screen.jpg", data: $0)] } ?? []
        Task {
            do {
                let client = PageClient(connection: try await model.store.connector.connect())
                await client.start()
                defer { Task { await client.close() } }
                _ = try await OperatorAPI(client: client).send(SessionRef(node: "local", name: "chief"), text: text, images: images)
                ReportPresenter.dismiss()
            } catch {
                self.error = error.localizedDescription
                sending = false
            }
        }
    }
}
#endif
