#if os(macOS)
import AppKit
import SwiftUI
import OperatorUI

// `swift run OperatorMac` starts the app without Xcode; a process started from a shell is not a
// regular app until it says so.
struct OperatorMacApp: App {
    init() {
        NSApplication.shared.setActivationPolicy(.regular)
        NSApplication.shared.activate(ignoringOtherApps: true)
    }

    var body: some Scene { OperatorScene() }
}

OperatorMacApp.main()
#else
print("OperatorMac runs on macOS; on Linux only OperatorCore builds and tests.")
#endif
