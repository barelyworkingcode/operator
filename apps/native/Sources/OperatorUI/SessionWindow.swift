#if canImport(SwiftUI) && os(macOS)
import SwiftUI
import OperatorCore

/// One session's or preview's page alone in a window. It shows nothing while the app is locked, as the main window.
struct SessionWindow: View {
    @Environment(AppModel.self) private var model
    let ref: PaneRef

    var body: some View {
        if model.needsLock && !model.lock.isUnlocked {
            LockView()
        } else {
            WebWorkspace(solo: ref)
                .frame(minWidth: 480, minHeight: 360)
        }
    }
}
#endif
