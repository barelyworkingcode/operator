import Foundation

/// The transcript of one dictation across the recognizer's resets. Apple's recognizer starts a fresh transcription after
/// a pause, or ends a task at its time limit; `text` keeps what came before (`committed`) and appends what is being heard.
public struct DictationText: Equatable, Sendable {
    private var committed = ""
    private var partial = ""
    private var start: Double?

    public init() {}

    /// Everything dictated so far.
    public var text: String {
        committed.isEmpty ? partial : partial.isEmpty ? committed : committed + " " + partial
    }

    /// Takes a result: the recognizer's whole transcription, and the timestamp of its first segment when it has one.
    /// An empty result keeps the text. A result that starts over a second earlier than the last one, or one that is shorter
    /// and opens with another word, is a new utterance: the last one is kept and this one appended. Anything else revises
    /// it; the second's slack lets a revision move the first segment's timestamp a little.
    public mutating func update(_ s: String, start: Double?) {
        if s.isEmpty { return commit() }
        if let old = self.start, let new = start, new + 1 < old { commit() }
        else if s.count < partial.count, Self.firstWord(s) != Self.firstWord(partial) { commit() }
        partial = s
        self.start = start
    }

    /// Takes a result from a recognizer that marks its own finals: it replaces what is being heard, and a final one is kept.
    public mutating func hear(_ s: String, final: Bool) {
        partial = s.trimmingCharacters(in: .whitespacesAndNewlines)
        start = nil
        if final { commit() }
    }

    /// Keeps what is being heard; the next result appends to it. For a task that ended while the person is still talking.
    public mutating func commit() {
        committed = text
        partial = ""
        start = nil
    }

    private static func firstWord(_ s: String) -> String {
        String(s.split(separator: " ").first ?? "").lowercased().filter { $0.isLetter || $0.isNumber }
    }
}
