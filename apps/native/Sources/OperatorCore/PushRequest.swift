import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif

/// The two requests that tell the chief where to send this device's Apple push: `PUT /app/push` with the
/// token, `DELETE /app/push` to forget it. Both go over the tailnet, where the device's name admits them.
public enum PushRequest {
    public static func register(base: URL, token: Data, env: String) -> URLRequest {
        var r = URLRequest(url: base.appendingPathComponent("app/push"))
        r.httpMethod = "PUT"
        r.setValue("application/json", forHTTPHeaderField: "Content-Type")
        let hex = token.map { String(format: "%02x", $0) }.joined()
        r.httpBody = try? JSONSerialization.data(withJSONObject: ["token": hex, "env": env], options: [.sortedKeys])
        return r
    }

    /// Sign-out waits for this one, so it gives up after 3 seconds.
    public static func remove(base: URL) -> URLRequest {
        var r = URLRequest(url: base.appendingPathComponent("app/push"))
        r.httpMethod = "DELETE"
        r.timeoutInterval = 3
        return r
    }
}

/// The APNs environment an iOS build's token belongs to, read from the `aps-environment` entitlement in its
/// `embedded.mobileprovision`: a Release build signed with a development profile still gets a sandbox token.
public enum PushEnvironment {
    public static func fromProvisioningProfile(data: Data) -> String? {
        guard let start = data.range(of: Data("<plist".utf8)),
              let end = data.range(of: Data("</plist>".utf8), in: start.lowerBound..<data.endIndex),
              let plist = try? PropertyListSerialization.propertyList(from: data[start.lowerBound..<end.upperBound], format: nil) as? [String: Any],
              let entitlements = plist["Entitlements"] as? [String: Any] else { return nil }
        switch entitlements["aps-environment"] as? String {
        case "development": return "sandbox"
        case "production": return "production"
        default: return nil
        }
    }
}
