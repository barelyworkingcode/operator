import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif

/// Signs in to a page with what exists today.
///
/// The key link (`op page link` prints `<base>/?key=<key>`) answers `302` with the cookie `op_page`.
/// It works on a node without HTTPS or without a passkey (a dev node). A node that serves HTTPS and
/// holds a passkey refuses the key; that node needs the pairing of DESIGN.md §1.4 (the browser passkey flow).
public enum PageSignIn {
    /// Splits a pasted link into its base and key.
    public static func parseKeyLink(_ text: String) -> (base: URL, key: String)? {
        guard let c = URLComponents(string: text.trimmingCharacters(in: .whitespacesAndNewlines)),
              let scheme = c.scheme, scheme == "http" || scheme == "https", let host = c.host,
              let key = c.queryItems?.first(where: { $0.name == "key" })?.value, !key.isEmpty
        else { return nil }
        var b = URLComponents()
        b.scheme = scheme
        b.host = host
        b.port = c.port
        guard let base = b.url else { return nil }
        return (base, key)
    }

    /// Picks the sign-in cookie out of a `Set-Cookie` header (several may be folded with commas).
    public static func cookie(fromSetCookie header: String) -> String? {
        for part in header.components(separatedBy: ",") {
            let pair = part.split(separator: ";", maxSplits: 1).first.map { $0.trimmingCharacters(in: .whitespaces) } ?? ""
            if pair.hasPrefix("op_page=") || pair.hasPrefix("op_page_s=") { return pair }
        }
        return nil
    }

    /// Trades the key for the cookie: GET `<base>/?key=<key>` without following the redirect.
    public static func signIn(keyLink: String, session: URLSession? = nil) async throws -> PageEndpoint {
        guard let (base, key) = parseKeyLink(keyLink) else {
            throw ClientError.signIn("paste the link `op page link` prints: <base>/?key=<key>")
        }
        var c = URLComponents(url: base, resolvingAgainstBaseURL: false)!
        c.path = "/"
        c.queryItems = [URLQueryItem(name: "key", value: key)]
        let delegate = NoRedirect()
        let s = session ?? URLSession(configuration: .ephemeral, delegate: delegate, delegateQueue: nil)
        let (_, resp) = try await s.data(for: URLRequest(url: c.url!))
        guard let http = resp as? HTTPURLResponse else { throw ClientError.signIn("no HTTP answer") }
        if http.statusCode == 401 {
            throw ClientError.signIn("the page refused the key: a node with HTTPS and a passkey takes no key")
        }
        guard let set = http.value(forHTTPHeaderField: "Set-Cookie"), let cookie = cookie(fromSetCookie: set) else {
            throw ClientError.signIn("the page set no sign-in cookie (HTTP \(http.statusCode))")
        }
        return PageEndpoint(base: base, cookie: cookie)
    }
}

final class NoRedirect: NSObject, URLSessionTaskDelegate, @unchecked Sendable {
    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}
