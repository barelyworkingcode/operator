#if canImport(SwiftUI)
import SwiftUI
import OperatorCore

enum AppWindow {
    static let main = "main"
    static let session = "session"
}

/// The app's one scene, shared by the iOS and macOS targets.
public struct OperatorScene: Scene {
    @State private var model = AppModel()
    @AppStorage(Prefs.appearanceKey) private var appearance = Appearance.system
    @Environment(\.scenePhase) private var phase

    public init() {}

    public var body: some Scene {
        WindowGroup(id: AppWindow.main) {
            RootView()
                .environment(model)
                .onOpenURL { model.open($0) }
                .onChange(of: phase) { _, p in model.scene(p) }
                #if os(macOS)
                .frame(minWidth: 860, minHeight: 560)
                #endif
        }
        #if os(macOS)
        .defaultSize(width: 1120, height: 760)
        #endif
        .commands { AppCommands(model: model) }
        #if os(macOS)
        // A session or preview in its own window, so it can sit on a second display.
        WindowGroup("Session", id: AppWindow.session, for: PaneRef.self) { $ref in
            if let ref {
                SessionWindow(ref: ref)
                    .environment(model)
                    .preferredColorScheme(appearance.scheme)
            }
        }
        .defaultSize(width: 780, height: 620)
        SwiftUI.Settings {
            SettingsView(inSheet: false)
                .environment(model)
                .preferredColorScheme(appearance.scheme)
        }
        MenuBarExtra {
            MenuBarContent().environment(model)
        } label: {
            MenuBarLabel().environment(model)
        }
        #endif
    }
}

/// The app's window: the chief's page with the native extras around it, or the lock.
public struct RootView: View {
    @Environment(AppModel.self) private var model
    @AppStorage(Prefs.appearanceKey) private var appearance = Appearance.system
    @Environment(\.scenePhase) private var phase
    #if os(iOS)
    @AppStorage(Prefs.nativeShellKey) private var nativeShell = false
    #endif

    public init() {}

    private var voiceShown: Binding<Bool> {
        Binding(get: { model.voice.active && !(model.needsLock && !model.lock.isUnlocked) },
                set: { if !$0 { model.voice.end() } })
    }

    public var body: some View {
        @Bindable var model = model
        Group {
            if model.needsLock && !model.lock.isUnlocked {
                LockView()
            } else {
                #if os(macOS)
                WebWorkspace()
                #elseif os(iOS)
                if nativeShell { NativeShell() } else { PhoneWebWorkspace() }
                #endif
            }
        }
        .sheet(isPresented: $model.showSettings) { SettingsView() }
        // Behind the lock the conversation keeps running; it shows again once unlocked.
        #if os(iOS)
        .fullScreenCover(isPresented: voiceShown) { VoiceModeView() }
        #else
        .sheet(isPresented: voiceShown) { VoiceModeView() }
        #endif
        .preferredColorScheme(appearance.scheme)
        .onChange(of: model.store.connection) { _, c in model.notifier.connection(live: c == .live) }
        .onChange(of: model.store.inbox) { _, items in model.notifier.update(items, showing: model.selection) }
        #if os(iOS) && canImport(ActivityKit)
        // initial: a launch whose inbox stays empty still ends an activity an earlier run left.
        .onChange(of: model.store.inbox, initial: true) { _, items in
            LiveInbox.shared.update(items, mesh: model.store.connector.label)
        }
        .onChange(of: model.store.sessions) { _, sessions in
            LiveSession.shared.sync(sessions: sessions, mesh: model.store.connector.label)
        }
        #endif
        .onChange(of: model.store.inbox.count) { _, n in model.notifier.badge(n) }
        .sensoryFeedback(.warning, trigger: model.notifier.raised)
        .onChange(of: model.selection) { model.lock.activity() }
        .onChange(of: model.lock.isUnlocked) { _, on in
            if !on {
                model.showSettings = false
                #if os(iOS)
                ReportPresenter.dismiss()
                #endif
            }
        }
        .task {
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 30_000_000_000)
                model.lock.check()
            }
        }
        #if os(iOS)
        .onReceive(NotificationCenter.default.publisher(for: .reportRequested)) { _ in ReportPresenter.open(model) }
        .overlay { if phase != .active { Rectangle().fill(.thickMaterial).ignoresSafeArea() } } // the app switcher shows a blur (D3)
        #endif
        .safeLinks()
    }
}
#endif
