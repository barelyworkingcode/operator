import XCTest
import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
@testable import OperatorCore

final class PushRequestTests: XCTestCase {
    func testRegisterAndRemove() throws {
        let base = URL(string: "https://chief.example.ts.net:8443")!
        let token = Data([0x00, 0xAB, 0xCD, 0xEF, 0x12])

        func profile(_ aps: String) -> Data {
            let plist = """
            <?xml version="1.0" encoding="UTF-8"?>
            <plist version="1.0"><dict><key>Entitlements</key><dict>
            <key>aps-environment</key><string>\(aps)</string></dict></dict></plist>
            """
            return Data([0x30, 0x82, 0x00]) + Data(plist.utf8) + Data([0xA0, 0x00])
        }
        let devEnv = try XCTUnwrap(PushEnvironment.fromProvisioningProfile(data: profile("development")))
        XCTAssertEqual(devEnv, "sandbox")
        XCTAssertEqual(PushEnvironment.fromProvisioningProfile(data: profile("production")), "production")
        XCTAssertNil(PushEnvironment.fromProvisioningProfile(data: Data("junk".utf8)))

        let put = PushRequest.register(base: base, token: token, env: devEnv)
        XCTAssertEqual(put.httpMethod, "PUT")
        XCTAssertEqual(put.url?.path, "/app/push")
        let body = try JSONSerialization.jsonObject(with: try XCTUnwrap(put.httpBody)) as? [String: String]
        XCTAssertEqual(body, ["token": "00abcdef12", "env": "sandbox"])

        let del = PushRequest.remove(base: base)
        XCTAssertEqual(del.httpMethod, "DELETE")
        XCTAssertEqual(del.url?.path, "/app/push")
    }
}
