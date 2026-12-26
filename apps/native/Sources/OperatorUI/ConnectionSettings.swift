#if canImport(SwiftUI)
import SwiftUI
import OperatorCore

/// The Connection section's fields and steps. Settings owns one, so its observers run once for the whole form
/// rather than once per section.
@MainActor
@Observable
final class ConnectForm {
    var chiefAddress = ""
    var tailnetLabel = ConnectForm.defaultLabel
    var tailnetAuthKey = ""
    var devAddress = ""
    var devKey = ""
    var devError: String?
    var devWorking = false
    var connectWhenJoined = false
    var advancedExpanded = false
    var openedLoginURL: URL?
    var confirmForget = false

    func appear(_ model: AppModel) {
        if chiefAddress.isEmpty, let b = model.pageBase, TailnetRouting.shouldUseProxy(for: b) || b.scheme == "https" {
            chiefAddress = b.absoluteString
        }
        if devAddress.isEmpty, case .page(let e) = model.source {
            devAddress = e.base.absoluteString
        }
        if let active = model.tailnet.activeConfig?.label, !active.isEmpty {
            tailnetLabel = active
        }
        if !model.tailnet.isEmbeddedAvailable {
            advancedExpanded = true
        }
    }

    var tailnetHostnamePreview: String? {
        try? TailnetHostname.normalize(tailnetLabel)
    }

    var tailnetHostnameError: String? {
        do {
            _ = try TailnetHostname.normalize(tailnetLabel)
            return nil
        } catch {
            return (error as? LocalizedError)?.errorDescription ?? "\(error)"
        }
    }

    var chiefBase: URL? {
        Self.parseBase(chiefAddress, defaultScheme: "https")
    }

    private var devBase: URL? {
        Self.parseBase(devAddress, defaultScheme: "http")
    }

    static func parseBase(_ raw: String, defaultScheme: String) -> URL? {
        var s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if !s.isEmpty, !s.contains("://") { s = "\(defaultScheme)://" + s }
        guard let c = URLComponents(string: s), c.scheme == "http" || c.scheme == "https",
              let host = c.host, !host.isEmpty else { return nil }
        var b = URLComponents()
        b.scheme = c.scheme
        b.host = host
        b.port = c.port
        return b.url
    }

    /// A pasted key link as it is, or the dev address with the key field.
    var devKeyLink: String? {
        if PageSignIn.parseKeyLink(devAddress) != nil { return devAddress }
        let k = devKey.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !k.isEmpty, let base = devBase, var c = URLComponents(url: base, resolvingAgainstBaseURL: false) else { return nil }
        c.path = "/"
        c.queryItems = [URLQueryItem(name: "key", value: k)]
        return c.string
    }

    /// The typed chief address wins; otherwise the chief the bridge found on the tailnet.
    func connectTarget(_ model: AppModel) -> URL? {
        chiefBase ?? model.tailnet.status.discoveredChief.flatMap { Self.parseBase($0.absoluteString, defaultScheme: "https") }
    }

    func canJoin(_ model: AppModel) -> Bool {
        let state = model.tailnet.status.state
        return model.tailnet.isEmbeddedAvailable && tailnetHostnamePreview != nil
            && state != .starting && state != .needsLogin
    }

    /// Starts the embedded node and connects to the chief once it is running. With no auth key the bridge
    /// starts an interactive Tailscale login; its sign-in page opens in the browser as soon as it arrives.
    func joinAndConnect(_ model: AppModel, authKey: String?, openURL: OpenURLAction, done: @MainActor () -> Void) {
        let key = authKey?.trimmingCharacters(in: .whitespacesAndNewlines)
        connectWhenJoined = true
        openedLoginURL = nil
        guard model.joinTailnet(label: tailnetLabel, authKey: (key?.isEmpty == false) ? key : nil) else {
            connectWhenJoined = false
            return
        }
        if model.tailnet.status.isRunning {
            connectAfterJoin(model, done: done)
        } else if let login = model.tailnet.status.loginURL {
            openedLoginURL = login
            openURL(login)
        }
    }

    /// Connects to the chief once joined; with no address typed and none discovered, opens Advanced for one.
    func connectAfterJoin(_ model: AppModel, done: @MainActor () -> Void) {
        connectWhenJoined = false
        if connectTarget(model) != nil {
            connectDirect(model, done: done)
        } else {
            advancedExpanded = true
        }
    }

    func connectDirect(_ model: AppModel, done: @MainActor () -> Void) {
        guard let url = connectTarget(model) else { return }
        model.use(.tailnet(url))
        done()
    }

    func signInDev(_ model: AppModel, done: @escaping @MainActor () -> Void) {
        guard let link = devKeyLink else { return }
        devWorking = true
        devError = nil
        Task {
            defer { devWorking = false }
            do {
                let e = try await PageSignIn.signIn(keyLink: link)
                devKey = ""
                devAddress = e.base.absoluteString
                model.use(.page(e))
                done()
            } catch {
                devError = (error as? LocalizedError)?.errorDescription ?? "\(error)"
            }
        }
    }

    static var defaultLabel: String {
        #if os(iOS)
        return UIDevice.current.userInterfaceIdiom == .pad ? "ipad" : "iphone"
        #else
        return "mac"
        #endif
    }
}

/// Settings' Connection: your chief directly over the embedded tailnet (`tag:op-human`), a dev page signed in with
/// its key. `done` runs after a connect (Settings as a sheet closes).
struct ConnectionSections: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    @Bindable var form: ConnectForm
    let done: @MainActor () -> Void

    var body: some View {
        Group {
            Section("Connection") {
                LabeledContent("Mesh", value: model.store.connector.label)
                LabeledContent("State", value: stateText)
                if model.store.credentialRefused {
                    HStack(alignment: .top, spacing: 8) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .foregroundStyle(.orange)
                            .accessibilityHidden(true)
                        Text(refusedMessage)
                            .font(.callout.weight(.medium))
                            .foregroundStyle(.primary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .padding(.vertical, 2)
                }
            }

            Section {
                LabeledContent("Tailnet", value: tailnetStatusText)

                if let err = model.tailnet.lastError, !err.isEmpty, !model.tailnet.status.isRunning {
                    Text(err)
                        .font(.callout)
                        .foregroundStyle(.orange)
                        .lineLimit(nil)
                        .fixedSize(horizontal: false, vertical: true)
                }

                VStack(alignment: .leading, spacing: 4) {
                    Text("Device label")
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                    TextField("Device label", text: $form.tailnetLabel, prompt: Text(ConnectForm.defaultLabel))
                        .labelsHidden()
                        .autocorrectionDisabled()
                        #if os(iOS)
                        .textInputAutocapitalization(.never)
                        #endif
                        .disabled(model.tailnet.status.isRunning || model.tailnet.status.state == .starting || model.tailnet.status.state == .needsLogin)
                    if let preview = form.tailnetHostnamePreview {
                        Text("Hostname: \(preview)")
                            .font(.caption.monospaced())
                            .foregroundStyle(.secondary)
                    } else if let validationError = form.tailnetHostnameError {
                        Text(validationError)
                            .font(.caption)
                            .foregroundStyle(.orange)
                            .lineLimit(nil)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }

                if model.tailnet.status.isRunning {
                    if let chief = form.connectTarget(model) {
                        LabeledContent("Chief", value: chief.host ?? chief.absoluteString)
                    } else {
                        Text("Signed in, but no chief (tag:op-chief or op-chief) was found on this tailnet. Enter the chief address under Advanced.")
                            .font(.callout.weight(.medium))
                            .foregroundStyle(.orange)
                            .lineLimit(nil)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    Button("Connect") { form.connectDirect(model, done: done) }
                        .buttonStyle(.borderedProminent)
                        .disabled(form.connectTarget(model) == nil)
                    Button("Leave & forget tailnet…", role: .destructive) {
                        form.connectWhenJoined = false
                        form.confirmForget = true
                    }
                } else {
                    Button(signInButtonTitle) { form.joinAndConnect(model, authKey: nil, openURL: openURL, done: done) }
                        .buttonStyle(.borderedProminent)
                        .disabled(!form.canJoin(model))

                    if let loginURL = model.tailnet.status.loginURL {
                        VStack(alignment: .leading, spacing: 6) {
                            Text("Waiting for Tailscale sign-in…")
                                .font(.callout.weight(.medium))
                            Link("Open Tailscale login", destination: loginURL)
                            Text(loginURL.absoluteString)
                                .font(.caption.monospaced())
                                .foregroundStyle(.secondary)
                                .textSelection(.enabled)
                                .lineLimit(nil)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                        Button("Cancel sign-in") {
                            form.connectWhenJoined = false
                            model.tailnet.stop()
                        }
                    }

                    if !model.tailnet.isEmbeddedAvailable, form.chiefBase != nil {
                        Button("Connect via system Tailscale") { form.connectDirect(model, done: done) }
                    }

                    if model.tailnet.status.state == .starting || model.tailnet.activeConfig != nil {
                        Button("Leave & forget tailnet…", role: .destructive) {
                            form.connectWhenJoined = false
                            form.confirmForget = true
                        }
                    }
                }

                DisclosureGroup("Advanced: chief address or auth key", isExpanded: $form.advancedExpanded) {
                    VStack(alignment: .leading, spacing: 4) {
                        Text("Chief address (optional)")
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                        TextField("Chief address", text: $form.chiefAddress, prompt: Text("Found automatically after sign-in"))
                            .labelsHidden()
                            .autocorrectionDisabled()
                            #if os(iOS)
                            .textInputAutocapitalization(.never)
                            .keyboardType(.URL)
                            #endif
                    }
                    if !model.tailnet.status.isRunning {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("One-time auth key (tag:op-human)")
                                .font(.subheadline)
                                .foregroundStyle(.secondary)
                            SecureField("One-time auth key", text: $form.tailnetAuthKey, prompt: Text("Dropped after join, never stored"))
                                .labelsHidden()
                                .autocorrectionDisabled()
                                #if os(iOS)
                                .textInputAutocapitalization(.never)
                                #endif
                        }
                        Button("Join with auth key") {
                            let key = form.tailnetAuthKey
                            form.tailnetAuthKey = "" // Drop immediately; never stored.
                            form.joinAndConnect(model, authKey: key, openURL: openURL, done: done)
                        }
                        .disabled(!form.canJoin(model) || form.tailnetAuthKey.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    }
                }

                if !model.tailnet.isEmbeddedAvailable {
                    Text("Embedded tsnet is not linked in this build. Run scripts/build-tsnet.sh --apple and build via Xcode, or connect via system Tailscale.")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(nil)
                        .fixedSize(horizontal: false, vertical: true)
                }
            } header: {
                Text("Chief (Embedded Tailnet)")
            } footer: {
                Text("Signs this device into your tailnet as human-<label> in the browser, finds the chief (tag:op-chief, or the host op-chief) and connects straight to its tailnet HTTPS page. Under Advanced you can set the chief address yourself or use a one-time tag:op-human auth key, dropped immediately and never stored. Tailnet state stays on this device only (excluded from iCloud backup); forgetting logs out and deletes it.")
                    .lineLimit(nil)
                    .fixedSize(horizontal: false, vertical: true)
            }

            Section {
                VStack(alignment: .leading, spacing: 4) {
                    Text("Address or key link")
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                    TextField("Address", text: $form.devAddress, prompt: Text("http://127.0.0.1:8443/?key=…"))
                        .labelsHidden()
                        .autocorrectionDisabled()
                        #if os(iOS)
                        .textInputAutocapitalization(.never)
                        .keyboardType(.URL)
                        #endif
                }
                VStack(alignment: .leading, spacing: 4) {
                    Text("Key")
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                    SecureField("Key", text: $form.devKey, prompt: Text("When the address has none"))
                        .labelsHidden()
                }
                Button(form.devWorking ? "Signing in…" : "Sign in with key") { form.signInDev(model, done: done) }
                    .disabled(form.devWorking || form.devKeyLink == nil)
                if let devError = form.devError {
                    Text(devError)
                        .font(.callout)
                        .foregroundStyle(.primary)
                        .lineLimit(nil)
                        .fixedSize(horizontal: false, vertical: true)
                }
            } header: {
                Text("Dev page")
            } footer: {
                Text("A local or dev node (`devnode.sh`) takes its key link and bypasses the embedded tailnet proxy. The app keeps only the sign-in cookie in this device's Keychain.")
                    .lineLimit(nil)
                    .fixedSize(horizontal: false, vertical: true)
            }

            Section {
                Button("Disconnect") {
                    model.use(.demo)
                    done()
                }
            }

            if let e = model.store.lastError {
                Section("Last error") {
                    Text(e)
                        .font(.footnote.monospaced())
                        .foregroundStyle(.primary)
                        .lineLimit(nil)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
    }

    private var stateText: String {
        switch model.store.connection {
        case .idle: return "offline"
        case .connecting: return "connecting"
        case .live: return "live"
        case .lost(let why): return "lost: \(why)"
        }
    }

    private var refusedMessage: String {
        if case .tailnet = model.source {
            return "The chief refused this device. Verify this device is signed in to the Tailscale account that owns the chief (owner_login) or is tagged tag:op-human (human-<label>)."
        }
        return "The page refused the sign-in. Sign in again."
    }

    private var tailnetStatusText: String {
        let st = model.tailnet.status
        switch st.state {
        case .stopped: return "Not joined"
        case .starting: return "Joining…"
        case .needsAuth: return "Needs auth key"
        case .needsLogin: return "Waiting for Tailscale sign-in…"
        case .running:
            let host = model.tailnet.activeConfig?.hostname
                ?? st.selfDNS?.split(separator: ".").first.map(String.init)
                ?? "human-\(form.tailnetLabel)"
            if let ip = st.selfIP, !ip.isEmpty {
                return "Connected as \(host) · \(ip)"
            }
            return "Connected as \(host)"
        case .error: return "Error"
        }
    }

    private var signInButtonTitle: String {
        switch model.tailnet.status.state {
        case .starting: return "Joining…"
        case .needsLogin: return "Waiting for sign-in…"
        default: return "Sign in with Tailscale"
        }
    }
}

/// The Connection section's observers, once for the whole Settings form: a finished sign-in connects, and the
/// Tailscale login page opens as soon as the bridge has it.
struct ConnectionObservers: ViewModifier {
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    let form: ConnectForm
    let done: @MainActor () -> Void

    func body(content: Content) -> some View {
        content
            .onAppear { form.appear(model) }
            .onChange(of: model.tailnet.status.state) { _, newState in
                if newState == .running, form.connectWhenJoined {
                    form.connectAfterJoin(model, done: done)
                }
            }
            .onChange(of: model.tailnet.status.loginURL) { _, url in
                if let url, form.connectWhenJoined, form.openedLoginURL != url {
                    form.openedLoginURL = url
                    openURL(url)
                }
            }
            .confirmationDialog("Forget embedded tailnet?", isPresented: Bindable(form).confirmForget) {
                Button("Forget tailnet", role: .destructive) {
                    form.connectWhenJoined = false
                    model.forgetTailnet()
                }
            } message: {
                Text("The app logs out of the embedded tailnet and deletes its local state directory. You will need to sign in with Tailscale again to rejoin.")
            }
    }
}
#endif
