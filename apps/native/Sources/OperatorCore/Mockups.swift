import Foundation

/// An open mockup pane, as the page's `mockups` follow event lists it. `url` is relative to the page:
/// `/mockups/<token>/<slug>/index.html`, and the token is its only credential.
public struct MockupPane: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var slug: String
    public var title: String
    public var url: String

    public init(id: String, slug: String, title: String, url: String) {
        self.id = id
        self.slug = slug
        self.title = title
        self.url = url
    }

    /// The document's URL on the page at `base`, or nil when `url` is not a mockup path of this pane.
    public func documentURL(base: URL) -> URL? {
        guard url.hasPrefix("/mockups/"), let u = URL(string: url, relativeTo: base)?.absoluteURL else { return nil }
        return allows(u, base: base) ? u : nil
    }

    /// Whether the viewer may navigate to `target`: the page's own origin, under this pane's `/mockups/<token>/<slug>/`.
    public func allows(_ target: URL, base: URL) -> Bool {
        guard target.scheme?.lowercased() == base.scheme?.lowercased(),
              target.host?.lowercased() == base.host?.lowercased(),
              Self.port(target) == Self.port(base),
              let slash = url.lastIndex(of: "/") else { return false }
        let dir = String(url[...slash])
        let path = target.path(percentEncoded: true)
        return dir.hasSuffix("/\(slug)/") && path.hasPrefix(dir) && !path.contains("/../")
    }

    static func port(_ u: URL) -> Int? {
        u.port ?? (u.scheme?.lowercased() == "https" ? 443 : u.scheme?.lowercased() == "http" ? 80 : nil)
    }
}

/// The page's `mockups` follow event: the open panes, and the chief's last focus request.
public struct MockupsEvent: Codable, Sendable, Equatable {
    public struct Focus: Codable, Sendable, Equatable {
        public var session: String
        public var seq: Int
    }

    public var panes: [MockupPane]
    public var focus: Focus?

    public init(panes: [MockupPane], focus: Focus? = nil) {
        self.panes = panes
        self.focus = focus
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        panes = try c.decodeIfPresent([MockupPane].self, forKey: .panes) ?? []
        focus = try c.decodeIfPresent(Focus.self, forKey: .focus)
    }
}
