#if os(macOS)
import SwiftUI
import AppKit
import OperatorCore

/// The Mac menu bar extra (DESIGN §3.3): how many questions and asks wait, the first few with Open and Go with it.
/// Questions arrive while the owner works in other apps; this is where they see them.
struct MenuBarContent: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        if model.needsLock && !model.lock.isUnlocked {
            Text("Operator is locked")
        } else {
            let items = model.store.inbox
            Text(items.isEmpty ? "Nothing needs you" : "\(items.count) need you")
            Divider()
            ForEach(items.prefix(6)) { item in
                switch item {
                case .question(let ref, let row, let q):
                    Menu("\(row.name): \(String(q.question.prefix(60)))") {
                        Button("Open") { open(ref) }
                        if let rec = q.recommendation, !rec.isEmpty {
                            Button("Go with it: \(String(rec.prefix(60)))") {
                                Task { _ = await model.store.acceptRecommendation(ref, question: q) }
                            }
                        }
                    }
                case .ask(let node, let a):
                    Button("Ask on \(node): \(a.command ?? a.method ?? "owner ask")") { open(nil) }
                }
            }
            if items.count > 6 {
                Button("\(items.count - 6) more…") { open(nil) }
            }
            let usage = model.store.usage
            if !usage.isEmpty {
                Divider()
                let now = Date()
                ForEach(usage) { t in
                    if t.windows.isEmpty {
                        Text("\(t.displayLabel): no reading")
                    }
                    ForEach(t.windows) { w in
                        Text(["\(t.displayLabel) \(w.displayLabel): \(w.percent)%", w.resets(now: now)]
                            .compactMap { $0 }.joined(separator: " · "))
                    }
                }
            }
        }
        Divider()
        Button("Open Operator") { open(nil) }
        SettingsLink { Text("Settings…") }
        Divider()
        Button("Quit Operator") { NSApp.terminate(nil) }
    }

    private func open(_ ref: SessionRef?) {
        if let ref { model.selection = ref }
        NSApp.activate(ignoringOtherApps: true)
        if let w = NSApp.windows.first(where: { $0.canBecomeMain && $0.isVisible }) {
            w.makeKeyAndOrderFront(nil)
        } else {
            openWindow(id: AppWindow.main)
        }
    }
}

/// The menu bar label: the tray, and the count when something waits.
struct MenuBarLabel: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        let n = model.store.inbox.count
        if n > 0 {
            Label("\(n)", systemImage: "tray.full").labelStyle(.titleAndIcon)
        } else {
            Image(systemName: "tray")
        }
    }
}
#endif
