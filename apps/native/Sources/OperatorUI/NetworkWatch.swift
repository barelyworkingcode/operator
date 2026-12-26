#if canImport(Network)
import Foundation
import Network

/// Tells the app when the device has a network again (airplane mode off, Wi-Fi back), so a lost connection
/// retries now rather than at the end of its backoff (up to 30 s).
@MainActor
final class NetworkWatch {
    private let monitor = NWPathMonitor()
    private var up: Bool?
    var onBack: @MainActor () -> Void = {}

    func start() {
        monitor.pathUpdateHandler = { [weak self] path in
            let ok = path.status == .satisfied
            Task { @MainActor in self?.changed(ok) }
        }
        monitor.start(queue: .main)
    }

    private func changed(_ ok: Bool) {
        let was = up
        up = ok
        if ok && was == false { onBack() }
    }
}
#endif
