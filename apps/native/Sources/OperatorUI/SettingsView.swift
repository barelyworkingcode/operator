#if canImport(SwiftUI)
import SwiftUI
import OperatorCore
#if os(iOS)
import AVFoundation
#endif

/// Light, dark, or as the system is.
enum Appearance: String, CaseIterable, Identifiable {
    case system = "System", light = "Light", dark = "Dark"
    var id: String { rawValue }

    var scheme: ColorScheme? {
        switch self {
        case .system: return nil
        case .light: return .light
        case .dark: return .dark
        }
    }
}

/// The app's settings: connection (embedded tailnet, dev page), lock, notifications, appearance, read-aloud voice (iOS), about.
/// A sheet on iOS (toolbar gear) and on the Mac also the Settings window (⌘,).
struct SettingsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @AppStorage(Prefs.idleKey) private var idleMinutes = AppLock.defaultIdleTimeout / 60
    @AppStorage(Prefs.appearanceKey) private var appearance = Appearance.system
    #if os(iOS)
    @AppStorage(Prefs.nativeShellKey) private var nativeShell = false
    #endif
    @State private var connect = ConnectForm()
    /// Shown as a sheet, with Done; in the Mac Settings window, without.
    var inSheet = true

    var body: some View {
        if model.needsLock && !model.lock.isUnlocked {
            Text("Operator is locked.").foregroundStyle(.secondary).padding(40) // the Mac Settings window too
        } else {
            settings
        }
    }

    private var settings: some View {
        @Bindable var model = model
        return NavigationStack {
            Form {
                ConnectionSections(form: connect, done: close)

                Section {
                    Toggle("Require Touch ID / Face ID", isOn: $model.lockEnabled)
                    if model.lockEnabled {
                        Stepper("Lock after \(Int(idleMinutes)) min idle or closed", value: $idleMinutes, in: 1...240, step: 1)
                        if model.needsLock && model.lock.isUnlocked {
                            Button("Lock now") {
                                model.lock.lock()
                                if inSheet { dismiss() }
                            }
                        }
                    }
                } header: {
                    Text("Lock")
                } footer: {
                    Text("When on, Operator asks for Touch ID, Face ID or the passcode when it opens and after it has been idle or closed this long.")
                        .lineLimit(nil)
                        .fixedSize(horizontal: false, vertical: true)
                }

                Section("Notifications") {
                    LabeledContent("Status", value: model.notifier.status)
                    #if os(iOS)
                    LabeledContent("Apple push", value: PushRegistration.shared.status)
                    #endif
                    Button("Send a test notification") { model.notifier.test() }
                }

                Section("Appearance") {
                    Picker("Appearance", selection: $appearance) {
                        ForEach(Appearance.allCases) { Text($0.rawValue).tag($0) }
                    }
                    .pickerStyle(.segmented)
                    #if os(iOS)
                    Toggle("Use new native UI", isOn: $nativeShell)
                    BackdropPicker()
                    #endif
                    HStack {
                        Stepper("Terminal text \(Int(model.display.terminalFontSize)) pt", value: terminalFontSize,
                                in: TerminalFontSize.range, step: 1)
                        Button("Reset") { model.display.resetTerminalText() }
                            .buttonStyle(.borderless)
                            .disabled(model.display.terminalFontSize == TerminalFontSize.standard)
                    }
                }

                VoiceModeSection(onOpen: close)

                #if os(iOS)
                VoiceSection()
                #endif

                Section("About") {
                    LabeledContent("Version", value: About.version)
                    LabeledContent("Build", value: About.build)
                    LabeledContent("Role", value: "Client only")
                    LabeledContent("Terminal", value: "SwiftTerm 1.99.5")
                    NavigationLink("Privacy & what is stored") {
                        PrivacyView()
                    }
                }
            }
            .formStyle(.grouped)
            .navigationTitle("Settings")
            .toolbar {
                if inSheet {
                    ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() }.keyboardShortcut(.cancelAction) }
                }
            }
        }
        .onChange(of: idleMinutes) { _, m in model.lock.idleTimeout = m * 60 }
        .modifier(ConnectionObservers(form: connect, done: close))
        #if os(macOS)
        .frame(minWidth: 560, idealWidth: 620, minHeight: 600, idealHeight: 720)
        #endif
    }

    private var terminalFontSize: Binding<Double> {
        let d = model.display
        return Binding(get: { d.terminalFontSize }, set: { d.setTerminalFontSize($0) })
    }

    /// After a connect: a sheet closes; the Mac Settings window stays.
    private func close() {
        if inSheet { dismiss() }
    }
}

#if os(iOS)
/// The read-aloud voice: Automatic or an installed voice, with a preview in the chosen voice.
private struct VoiceSection: View {
    @AppStorage(AppleTTSProvider.voiceKey) private var voice = ""
    @State private var preview = AppleTTSProvider()
    @State private var previewing = false

    var body: some View {
        Section {
            Picker("Voice", selection: $voice) {
                Text("Automatic (Best Installed)").tag("")
                ForEach(AppleTTSProvider.voices(), id: \.identifier) { Text(Self.label($0)).tag($0.identifier) }
            }
            Button(previewing ? "Stop" : "Test Voice") { previewing ? preview.stop() : test() }
        } header: {
            Text("Voice")
        } footer: {
            Text("For more natural voices, download Premium or Enhanced voices in iOS Settings › Accessibility › Spoken Content (or Read & Speak) › Voices.")
                .lineLimit(nil)
                .fixedSize(horizontal: false, vertical: true)
        }
        .onDisappear { preview.stop() }
    }

    private func test() {
        previewing = true
        preview.speak("Hello, this is how Operator reads replies aloud.") { _ in previewing = false }
    }

    private static func label(_ v: AVSpeechSynthesisVoice) -> String {
        switch v.quality {
        case .premium: return "\(v.name) (Premium)"
        case .enhanced: return "\(v.name) (Enhanced)"
        default: return v.name
        }
    }
}
#endif

/// Voice Mode: open it, and pick the project it talks to (Chief's choice follows what the chief advertises).
private struct VoiceModeSection: View {
    @Environment(AppModel.self) private var model
    @AppStorage(Prefs.voiceProjectKey) private var project = ""
    @AppStorage("voice.presence") private var style = VoicePresenceStyle.pip.rawValue
    @State private var names: [String] = []
    var onOpen: () -> Void

    var body: some View {
        Section {
            Button("Open Voice Mode") {
                model.voice.open()
                onOpen()
            }
            Picker("Project", selection: $project) {
                Text("Chief's choice").tag("")
                ForEach(names + (project.isEmpty || names.contains(project) ? [] : [project]), id: \.self) { Text($0).tag($0) }
            }
            Picker("Style", selection: $style) {
                ForEach(VoicePresenceStyle.allCases) { Text($0.title).tag($0.rawValue) }
            }
        } header: {
            Text("Voice Mode")
        } footer: {
            Text("Talk with an assistant project hands-free. Chief's choice uses the project your chief advertises, else the chief itself.")
                .lineLimit(nil)
                .fixedSize(horizontal: false, vertical: true)
        }
        .task { names = await model.store.projects().map(\.name) }
    }
}

/// Version and build, from the bundle. The build is the git commit a build phase writes into Info.plist.
enum About {
    static var version: String {
        Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "dev"
    }

    static var build: String {
        let sha = Bundle.main.object(forInfoDictionaryKey: "OPBuildSHA") as? String
        let n = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String
        switch (sha, n) {
        case let (sha?, n?) where !sha.isEmpty: return "\(sha) (\(n))"
        case let (sha?, nil) where !sha.isEmpty: return sha
        default: return "dev (no bundle)"
        }
    }
}
#endif
