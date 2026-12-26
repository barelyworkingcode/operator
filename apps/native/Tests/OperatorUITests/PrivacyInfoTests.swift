import XCTest
@testable import OperatorUI

final class PrivacyInfoTests: XCTestCase {
    func testSectionsCoverLocalStateKeychainNetworkAndRevocation() {
        let ids = PrivacyInfo.sections.map(\.id)
        XCTAssertEqual(Set(ids).count, ids.count, "section ids must be unique")
        XCTAssertTrue(ids.contains("local-state"))
        XCTAssertTrue(ids.contains("keychain"))
        XCTAssertTrue(ids.contains("network"))
        XCTAssertTrue(ids.contains("revocation"))

        for section in PrivacyInfo.sections {
            XCTAssertFalse(section.title.isEmpty)
            XCTAssertFalse(section.items.isEmpty)
            let itemIDs = section.items.map(\.id)
            XCTAssertEqual(Set(itemIDs).count, itemIDs.count)
            for item in section.items {
                XCTAssertFalse(item.title.isEmpty)
                XCTAssertFalse(item.detail.isEmpty)
            }
        }
    }

    func testDisclosuresNameKeychainServiceTailnetAndClientOnlyScope() {
        let allText = PrivacyInfo.sections
            .flatMap { [$0.title, $0.footer ?? ""] + $0.items.flatMap { [$0.title, $0.detail] } }
            .joined(separator: "\n")

        XCTAssertTrue(allText.contains(PrivacyInfo.keychainService))
        XCTAssertTrue(allText.contains("ThisDeviceOnly"))
        XCTAssertTrue(allText.contains("tag:op-human"))
        XCTAssertTrue(allText.contains("never stored"))
        XCTAssertTrue(allText.contains("7180"))
        XCTAssertTrue(allText.contains("No third-party analytics and no crash reporting service."))
        XCTAssertTrue(allText.contains("Reports you send"))
        XCTAssertTrue(allText.contains("Usage counts"))
        XCTAssertFalse(allText.lowercased().contains("no telemetry"))
        XCTAssertFalse(allText.contains("Secure Enclave"))
        XCTAssertFalse(allText.contains("op page apps rm"))
    }
}
