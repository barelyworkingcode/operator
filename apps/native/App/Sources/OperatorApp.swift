import SwiftUI
import OperatorCore
import OperatorUI
#if canImport(OperatorTSNet)
import OperatorTSNet
#endif

@main
struct OperatorApp: App {
    #if os(iOS)
    @UIApplicationDelegateAdaptor(PushAppDelegate.self) private var pushDelegate
    #endif

    init() {
        #if canImport(OperatorTSNet)
        EmbeddedTailnetBridge.register(symbols: TailnetCSymbols(
            start: op_tsnet_start,
            status: op_tsnet_status,
            stop: op_tsnet_stop,
            logout: op_tsnet_logout,
            free: op_tsnet_free,
            mockupProxy: op_tsnet_mockup_proxy,
            rebind: op_tsnet_rebind
        ))
        #endif
    }

    var body: some Scene { OperatorScene() }
}
