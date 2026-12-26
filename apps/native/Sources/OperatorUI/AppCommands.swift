#if canImport(SwiftUI)
import SwiftUI
import OperatorCore

struct TerminalInputToggleKey: FocusedValueKey {
    typealias Value = () -> Void
}

extension FocusedValues {
    var terminalInputToggle: (() -> Void)? {
        get { self[TerminalInputToggleKey.self] }
        set { self[TerminalInputToggleKey.self] = newValue }
    }
}

struct WebReloadKey: FocusedValueKey {
    typealias Value = () -> Void
}

extension FocusedValues {
    var webReload: (() -> Void)? {
        get { self[WebReloadKey.self] }
        set { self[WebReloadKey.self] = newValue }
    }
}

/// The menu bar on a Mac, and the ⌘ overlay of an iPad keyboard: every shortcut has its menu entry.
/// Nothing works while the app is locked.
struct AppCommands: Commands {
    let model: AppModel
    @FocusedValue(\.terminalInputToggle) private var toggleInput
    @FocusedValue(\.webReload) private var reload

    private var locked: Bool { model.needsLock && !model.lock.isUnlocked }

    var body: some Commands {
        // Empty: a second main window would fight over the one page's host handle.
        CommandGroup(replacing: .newItem) {}
        CommandGroup(after: .toolbar) {
            #if os(macOS)
            Button("Reload Page") { reload?() }
                .keyboardShortcut("r")
                .disabled(locked || reload == nil)
            #endif
            Button("Connection…") { model.showSettings = true }
                .keyboardShortcut("k", modifiers: [.command, .shift])
            #if os(macOS)
            Divider()
            Group {
                Button("Zoom In") { model.display.zoomIn() }
                    .keyboardShortcut("+")
                Button("Zoom Out") { model.display.zoomOut() }
                    .keyboardShortcut("-")
                Button("Actual Size") { model.display.resetZoom() }
                    .keyboardShortcut("0")
            }
            .disabled(locked)
            #endif
        }
        CommandMenu("Session") {
            Button("Take or Release Terminal Keys") { toggleInput?() }
                .keyboardShortcut("t", modifiers: [.command, .shift])
                .disabled(locked || toggleInput == nil)
        }
        CommandMenu("Go") {
            Group {
                let list = model.listOrder.prefix(9)
                ForEach(Array(list.enumerated()), id: \.element.ref) { i, s in
                    Button(s.row.displayTitle) { model.open(sessionAt: i) }
                        .keyboardShortcut(KeyEquivalent(Character(String(i + 1))))
                }
                Divider()
                Button("Next Session") { model.step(1) }
                    .keyboardShortcut(".", modifiers: .control)
                Button("Previous Session") { model.step(-1) }
                    .keyboardShortcut(",", modifiers: .control)
            }
            .disabled(locked)
        }
    }
}
#endif
