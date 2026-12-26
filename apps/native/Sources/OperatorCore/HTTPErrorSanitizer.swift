import Foundation

/// Turns raw HTTP error bodies (JSON `{"error":...}`, HTML error pages, or multi-line plain text)
/// into a single readable sentence suitable for UI alerts and banners.
public enum HTTPErrorSanitizer {
    public static func isHTML(_ body: Data, contentType: String? = nil) -> Bool {
        if let ct = contentType?.lowercased(), ct.contains("text/html") { return true }
        let sample = String(decoding: body.prefix(4096), as: UTF8.self)
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
        return sample.hasPrefix("<!doctype") || sample.hasPrefix("<html")
            || sample.contains("<!doctype html") || sample.contains("<html")
    }

    public static func singleSentence(_ raw: String, maxLength: Int = 200) -> String {
        let firstLine = raw.split(whereSeparator: \.isNewline)
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .first { !$0.isEmpty } ?? ""
        let collapsed = firstLine.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        guard collapsed.count > maxLength else { return collapsed }
        let idx = collapsed.index(collapsed.startIndex, offsetBy: maxLength)
        let prefix = collapsed[..<idx]
        if let space = prefix.lastIndex(of: " "), space > collapsed.startIndex {
            return String(prefix[..<space]) + "…"
        }
        return String(prefix) + "…"
    }

    public static func htmlErrorMessage(status: Int) -> String {
        switch status {
        case 401: return "Authentication required (HTTP 401)."
        case 403: return "Access denied by the page (HTTP 403)."
        case 404: return "This endpoint is not available on the page (HTTP 404)."
        case 405: return "Request method not allowed by the page (HTTP 405)."
        case 409: return "The page could not complete the request (HTTP 409)."
        case 500...599: return "The page returned a server error (HTTP \(status))."
        default: return "The page returned an unexpected HTML error (HTTP \(status))."
        }
    }

    public static func message(status: Int, body: Data, contentType: String? = nil) -> String {
        if let v = try? JSONDecoder.op.decode(JSONValue.self, from: body),
           let e = v["error"]?.stringValue {
            let cleaned = singleSentence(e)
            if !cleaned.isEmpty { return cleaned }
        }
        if isHTML(body, contentType: contentType) {
            return htmlErrorMessage(status: status)
        }
        return singleSentence(String(decoding: body, as: UTF8.self))
    }
}
