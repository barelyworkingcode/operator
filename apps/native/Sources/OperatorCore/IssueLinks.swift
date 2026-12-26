import Foundation

/// The Azure DevOps app's address for a work item's page.
public enum WorkItemLink {
    /// `devopstogo://dev.azure.com/{org}/{project}/_workitems/edit/{id}` for exactly that https page, else nil: the app
    /// refuses any other form.
    public static func appURL(_ url: URL) -> URL? {
        let address = url.absoluteString
        guard let c = URLComponents(string: address), let scheme = c.scheme,
              scheme.lowercased() == "https", c.host?.lowercased() == "dev.azure.com",
              c.user == nil, c.password == nil, c.port == nil, c.query == nil, c.fragment == nil else { return nil }
        let parts = c.percentEncodedPath.split(separator: "/", omittingEmptySubsequences: false)
        guard parts.count == 6, parts[0].isEmpty, !parts[1].isEmpty, !parts[2].isEmpty, parts[3] == "_workitems", parts[4] == "edit",
              parts[5].utf8.allSatisfy({ (48...57).contains($0) }), Int(parts[5]) != nil else { return nil }
        return URL(string: "devopstogo" + address.dropFirst(scheme.count))
    }
}

/// The issue references in a message (`#N`, `AB#N`, `project#N`) and the pages they link to.
/// A context is the project whose issues a bare `#N` names: nil for the chief's own, `""` for none.
public struct IssueLinks: Sendable, Equatable {
    /// Issue address by lowercased project name, `{number}` where the number goes; empty for a project without one.
    public let templates: [String: String]
    /// The issue address of the chief's own repo.
    public let chief: String?

    public init(templates: [String: String] = [:], chief: String? = nil) {
        self.templates = Dictionary(templates.map { ($0.lowercased(), $1) }, uniquingKeysWith: { a, _ in a })
        self.chief = chief
    }

    /// The work item address of the one Azure DevOps organisation the projects are in, else empty. It names no project:
    /// Azure DevOps redirects it to the item's own.
    private var organisationTemplate: String {
        let host = "https://dev.azure.com/"
        let names = Set(templates.values.filter { $0.hasPrefix(host) }.map { $0.dropFirst(host.count).prefix { $0 != "/" }.lowercased() })
        return names.count == 1 ? host + names.first! + "/_workitems/edit/{number}" : ""
    }

    // An ellipsis after the number marks a cut text, whose number may have lost digits.
    private static let reference = try! NSRegularExpression(
        pattern: "(^|[^A-Za-z0-9_./#-])([A-Za-z0-9][A-Za-z0-9-]{0,40})?#([1-9][0-9]{0,6})(?![A-Za-z0-9_…])")
    private static let address = try! NSRegularExpression(pattern: #"https?://\S*"#, options: .caseInsensitive)
    private static let pullRequest = try! NSRegularExpression(pattern: #"\b(pr|pull request)\s+"#, options: .caseInsensitive)

    /// The references in `text` that link, in order, each without the character before it.
    public func matches(in text: String, context: String?) -> [(Range<String.Index>, URL)] {
        guard text.contains("#") else { return [] }
        let own = (context.map { templates[$0.lowercased()] } ?? chief) ?? ""
        let ado = own.contains("/_workitems/"), organisation = context == nil ? organisationTemplate : ""
        let all = NSRange(text.startIndex..., in: text)
        let skipped = Self.address.matches(in: text, range: all).map(\.range) + Self.fences(in: text)
        let pulls = ado ? Set(Self.pullRequest.matches(in: text, range: all).map { NSMaxRange($0.range) }) : []
        return Self.reference.matches(in: text, range: all).compactMap { m in
            let start = NSMaxRange(m.range(at: 1))
            guard !skipped.contains(where: { NSLocationInRange(start, $0) }),
                  let range = Range(NSRange(location: start, length: NSMaxRange(m.range) - start), in: text),
                  let number = Range(m.range(at: 3), in: text) else { return nil }
            let template: String
            if let name = Range(m.range(at: 2), in: text) {
                let key = text[name].lowercased()
                if let known = templates[key] {
                    template = known
                } else if key == "operator-chief" {
                    template = chief ?? ""
                } else {
                    template = key != "ab" ? "" : ado ? own : organisation
                }
            } else {
                template = pulls.contains(start) ? "" : own
            }
            guard !template.isEmpty, let url = URL(string: template.replacingOccurrences(of: "{number}", with: text[number])) else { return nil }
            return (range, url)
        }
    }

    #if canImport(Darwin)
    /// `a` with its references linked, except where they touch code, inline HTML or a link.
    public func linked(_ a: AttributedString, context: String?) -> AttributedString {
        guard a.characters.contains("#") else { return a }
        let text = String(a.characters)
        var out = a
        for (range, url) in matches(in: text, context: context) {
            let start = a.unicodeScalars.index(a.startIndex, offsetBy: text.unicodeScalars.distance(from: text.startIndex, to: range.lowerBound))
            let end = a.unicodeScalars.index(start, offsetBy: text.unicodeScalars.distance(from: range.lowerBound, to: range.upperBound))
            let taken = a[start..<end].runs.contains {
                $0.link != nil || !($0.inlinePresentationIntent ?? []).isDisjoint(with: [.code, .inlineHTML])
            }
            if !taken { out[start..<end].link = url }
        }
        return out
    }
    #endif

    private static func fences(in text: String) -> [NSRange] {
        guard text.contains("```") || text.contains("~~~") else { return [] }
        var fence = CodeFence()
        return text.split(whereSeparator: \.isNewline).filter { fence.take($0) }.map { NSRange($0.startIndex..<$0.endIndex, in: text) }
    }
}

/// Follows a text's lines through its ``` and ~~~ code blocks.
struct CodeFence {
    private var mark: Character?
    private var length = 0

    var isOpen: Bool { mark != nil }

    /// Reads the next line; true when it belongs to a code block, its fences included.
    mutating func take(_ line: Substring) -> Bool {
        let body = line.drop { $0.isWhitespace }
        guard let first = body.first else { return isOpen }
        let run = body.prefix { $0 == first }.count, rest = body.dropFirst(run)
        if let mark {
            if first == mark, run >= length, rest.allSatisfy(\.isWhitespace) { self.mark = nil }
            return true
        }
        // A backtick later on the line makes it inline code, not a fence.
        guard run >= 3, first == "~" || (first == "`" && !rest.contains("`")) else { return false }
        (mark, length) = (first, run)
        return true
    }
}
