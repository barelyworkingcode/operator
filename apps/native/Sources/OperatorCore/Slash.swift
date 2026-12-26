import Foundation

/// One command a session accepts (`slash` with `list: true`). `args` is none, optional or required.
public struct SlashCommand: Codable, Sendable, Equatable, Identifiable {
    public var name: String
    public var args: String
    public var arg: String?
    public var summary: String
    /// "op" for op's own rows; nil or empty is the session's tool.
    public var source: String?

    public var id: String { name }

    public init(name: String, args: String = "none", arg: String? = nil, summary: String = "", source: String? = nil) {
        self.name = name
        self.args = args
        self.arg = arg
        self.summary = summary
        self.source = source
    }

    /// The command as a person types it: `/compact [instructions]`.
    public var usage: String {
        switch args {
        case "required": return "/\(name) <\(arg ?? "arg")>"
        case "optional": return "/\(name) [\(arg ?? "arg")]"
        default: return "/\(name)"
        }
    }

    /// What picking the row puts in the message box: the command, and a space when it takes an argument.
    public var fill: String { args == "none" ? "/\(name)" : "/\(name) " }
}

/// The answer of `slash` with `list: true`.
public struct SlashList: Codable, Sendable, Equatable {
    public var name: String
    public var adapter: String
    public var commands: [SlashCommand]

    public init(name: String, adapter: String, commands: [SlashCommand]) {
        self.name = name
        self.adapter = adapter
        self.commands = commands
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        adapter = try c.decodeIfPresent(String.self, forKey: .adapter) ?? ""
        commands = try c.decodeIfPresent([SlashCommand].self, forKey: .commands) ?? []
    }

    /// The rows the message box offers, as the page's hint: a Claude session's tool commands; op's own rows and
    /// other tools offer none.
    public var hints: [SlashCommand] {
        adapter == "claude-stream-json" ? commands.filter { $0.source != "op" } : []
    }

    /// The rows whose name starts with the typed word, when the text is `/` and a word (`^/[a-z-]*$`); op's rows first.
    public static func matches(_ list: [SlashCommand], text: String) -> [SlashCommand] {
        guard text.first == "/", text.dropFirst().allSatisfy({ ("a"..."z").contains($0) || $0 == "-" }) else { return [] }
        let word = text.dropFirst()
        let hits = list.filter { $0.name.hasPrefix(word) }
        return hits.filter { $0.source == "op" } + hits.filter { $0.source != "op" }
    }
}
