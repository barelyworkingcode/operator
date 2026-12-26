#if canImport(SwiftUI)
import SwiftUI
import OperatorCore

/// What a locked app shows: nothing of the mesh, one way in (D3). It asks as soon as it appears.
struct LockView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        let lock = model.lock
        VStack(spacing: 16) {
            Image(systemName: "lock.fill").font(.largeTitle).foregroundStyle(.secondary)
            Text("Operator is locked").font(.title3.weight(.semibold))
            Button(lock.state == .unlocking ? "Unlocking…" : "Unlock") {
                Task { await lock.unlock() }
            }
            .buttonStyle(.borderedProminent)
            .disabled(lock.state == .unlocking)
            if let e = lock.lastError {
                Text(e).font(.footnote).foregroundStyle(.secondary).multilineTextAlignment(.center)
            }
            Button("Disconnect") { model.use(.demo) }
                .buttonStyle(.borderless)
                .font(.footnote)
        }
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(.background)
        .task { await lock.unlock() }
    }
}
#endif
