import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class DisplaySettingsTests: XCTestCase {
    private func defaults() throws -> UserDefaults {
        let d = try XCTUnwrap(UserDefaults(suiteName: "DisplaySettingsTests"))
        d.removePersistentDomain(forName: "DisplaySettingsTests")
        return d
    }

    func testDefaultsThenPersistsEachChoice() async throws {
        let d = try defaults()
        let s = DisplaySettings(defaults: d)
        XCTAssertEqual(s.textSize, .standard)
        XCTAssertEqual(s.fontFamily, .system)
        XCTAssertEqual(s.density, .comfortable)
        XCTAssertEqual(s.terminalFontSize, 13)
        XCTAssertEqual(s.pageZoom, 1)
        XCTAssertEqual(s.backdrop, .mesh)

        s.textSize = .large
        s.fontFamily = .serif
        s.density = .compact
        s.setTerminalFontSize(16)
        s.setPageZoom(1.2)
        s.backdrop = .ridge
        XCTAssertEqual(d.string(forKey: "display.textSize"), "large")

        let again = DisplaySettings(defaults: d)
        XCTAssertEqual(again.textSize, .large)
        XCTAssertEqual(again.fontFamily, .serif)
        XCTAssertEqual(again.density, .compact)
        XCTAssertEqual(again.terminalFontSize, 16)
        XCTAssertEqual(again.pageZoom, 1.2)
        XCTAssertEqual(again.backdrop, .ridge)
    }

    func testPageZoomStepsClampsAndResets() async throws {
        let s = DisplaySettings(defaults: try defaults())
        s.zoomIn()
        XCTAssertEqual(s.pageZoom, 1.1)
        s.zoomOut()
        s.zoomOut()
        XCTAssertEqual(s.pageZoom, 0.9)
        s.setPageZoom(5)
        XCTAssertEqual(s.pageZoom, 2)
        s.setPageZoom(0)
        XCTAssertEqual(s.pageZoom, 0.7)
        s.resetZoom()
        XCTAssertEqual(s.pageZoom, 1)
    }

    func testTerminalFontSizeStepsClampsAndResets() async throws {
        let s = DisplaySettings(defaults: try defaults())
        s.biggerTerminalText()
        XCTAssertEqual(s.terminalFontSize, 14)
        s.smallerTerminalText()
        s.smallerTerminalText()
        XCTAssertEqual(s.terminalFontSize, 12)
        s.setTerminalFontSize(40)
        XCTAssertEqual(s.terminalFontSize, 24)
        XCTAssertFalse(s.canEnlargeTerminalText)
        s.setTerminalFontSize(2)
        XCTAssertEqual(s.terminalFontSize, 9)
        XCTAssertFalse(s.canShrinkTerminalText)
        s.resetTerminalText()
        XCTAssertEqual(s.terminalFontSize, 13)
    }

    func testTextSizeAndDensityHelpers() async {
        XCTAssertEqual(TextSize.standard.points(13), 13)
        XCTAssertEqual(TextSize.large.points(13), 14.5)
        XCTAssertEqual(TextSize.standard.rawValue, "default")
        XCTAssertLessThan(Density.compact.entrySpacing, Density.comfortable.entrySpacing)
    }
}
