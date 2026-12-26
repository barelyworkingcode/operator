import XCTest
@testable import OperatorUI

final class LockPolicyTests: XCTestCase {
    func testLocksWhenOnOrAsked() {
        XCTAssertFalse(LockPolicy.applies(environment: [:], enabled: false))
        XCTAssertTrue(LockPolicy.applies(environment: [:], enabled: true))
        XCTAssertTrue(LockPolicy.applies(environment: ["OP_APP_LOCK": "1"], enabled: false))
    }
}
