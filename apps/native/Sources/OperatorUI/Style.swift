#if canImport(SwiftUI)
import SwiftUI
import OperatorCore

#if os(iOS)
/// Opens a web address: a work item in the Azure DevOps app when it is installed, anything else in the browser.
@MainActor func openLink(_ url: URL) {
    guard let app = WorkItemLink.appURL(url) else {
        UIApplication.shared.open(url)
        return
    }
    UIApplication.shared.open(app) { opened in
        if !opened { UIApplication.shared.open(url) }
    }
}
#endif

/// Links open only for absolute http(s) addresses, as on the page.
struct SafeLinks: ViewModifier {
    func body(content: Content) -> some View {
        content.environment(\.openURL, OpenURLAction { url in
            guard url.scheme == "https" || url.scheme == "http" else { return .discarded }
            #if os(iOS)
            openLink(url)
            return .handled
            #else
            return .systemAction
            #endif
        })
    }
}

extension View {
    func safeLinks() -> some View { modifier(SafeLinks()) }
}
#endif
