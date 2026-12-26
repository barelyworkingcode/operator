import Foundation
import XCTest
@testable import OperatorCore

final class WebHostTests: XCTestCase {
    func testParse() throws {
        let theme = try XCTUnwrap(HostMessage.parse([
            "type": "themeChanged", "backdrop": "#0f1316", "dark": true,
        ]))
        guard case let .themeChanged(backdrop, dark) = theme else {
            return XCTFail("Expected a theme change, got \(theme)")
        }
        XCTAssertEqual(backdrop.red, 15.0 / 255, accuracy: 0.000001)
        XCTAssertEqual(backdrop.green, 19.0 / 255, accuracy: 0.000001)
        XCTAssertEqual(backdrop.blue, 22.0 / 255, accuracy: 0.000001)
        XCTAssertTrue(dark)

        XCTAssertEqual(
            HostMessage.parse(["type": "openWindow", "session": "local/claude-1"]),
            .openWindow(.session(SessionRef(node: "local", name: "claude-1")), drop: nil)
        )
        XCTAssertEqual(
            HostMessage.parse(["type": "openWindow", "session": "local/tc-1", "x": 1312, "y": 172]),
            .openWindow(.session(SessionRef(node: "local", name: "tc-1")), drop: HostPoint(x: 1312, y: 172))
        )
        XCTAssertEqual(
            HostMessage.parse(["type": "openWindow", "preview": "mockup:m1", "x": 10, "y": 20]),
            .openWindow(.preview("mockup:m1"), drop: HostPoint(x: 10, y: 20))
        )
        XCTAssertEqual(HostMessage.parse(["type": "composer", "visible": true]), .composer(ComposerState(visible: true)))
        XCTAssertEqual(
            HostMessage.parse(["type": "composer", "visible": true, "hasText": true, "micAvailable": true, "micState": "recording", "zoomed": true]),
            .composer(ComposerState(visible: true, hasText: true, micAvailable: true, micState: .recording, zoomed: true))
        )
        XCTAssertEqual(
            HostMessage.parse(["type": "composer", "visible": false, "mode": "triage", "sheet": true]),
            .composer(ComposerState(visible: false, mode: .triage, sheet: true))
        )
        XCTAssertEqual(
            HostMessage.parse(["type": "composer", "visible": false, "mode": "pulse"]),
            .composer(ComposerState(visible: false, mode: .pulse))
        )
        XCTAssertNil(HostMessage.parse(["type": "composer", "visible": true, "micState": "loud"]))
        XCTAssertNil(HostMessage.parse(["type": "composer", "visible": true, "hasText": "yes"]))
        XCTAssertNil(HostMessage.parse(["type": "composer", "visible": false, "mode": "x"]))
        XCTAssertNil(HostMessage.parse(["type": "composer", "visible": false, "sheet": "yes"]))
        XCTAssertNil(HostMessage.parse(["type": "unknown"]))
        XCTAssertEqual(HostMessage.parse(["type": "openSettings"]), .openSettings)
        XCTAssertEqual(HostMessage.parse(["type": "openVoice", "session": "local/claude-1"]), .openVoice(SessionRef(node: "local", name: "claude-1")))
        XCTAssertNil(HostMessage.parse(["type": "openVoice", "session": "claude-1"]))

        XCTAssertEqual(HostMessage.parse(["type": "voice", "command": "sttStart"]), .voice(.sttStart))
        XCTAssertEqual(HostMessage.parse(["type": "voice", "command": "sttStop"]), .voice(.sttStop))
        XCTAssertEqual(HostMessage.parse(["type": "voice", "command": "sttCancel"]), .voice(.sttCancel))
        XCTAssertEqual(HostMessage.parse(["type": "voice", "command": "ttsStop"]), .voice(.ttsStop))
        XCTAssertEqual(HostMessage.parse(["type": "voice", "command": "ttsSpeak", "text": "Hello"]), .voice(.ttsSpeak("Hello")))

        let slot: [String: Any] = ["id": "local/tc-1", "x": 4, "y": 8, "width": 300, "height": 200]
        XCTAssertEqual(
            HostMessage.parse(["type": "terminalSlots", "occluded": false, "slots": [slot]]),
            .terminalSlots(occluded: false, slots: [
                TerminalSlot(ref: SessionRef(node: "local", name: "tc-1"), x: 4, y: 8, width: 300, height: 200),
            ])
        )
        var negative = slot
        negative["width"] = -1
        XCTAssertNil(HostMessage.parse(["type": "terminalSlots", "occluded": false, "slots": [negative]]))
    }

    func testNavigationPolicy() throws {
        let origin = try XCTUnwrap(URL(string: "https://chief.example.ts.net/"))
        let session = try XCTUnwrap(URL(string: "https://chief.example.ts.net/#s=local%2Fclaude-1"))
        let external = try XCTUnwrap(URL(string: "https://github.com/acme/x/issues/1"))
        let file = try XCTUnwrap(URL(string: "file:///example.html"))
        let cases: [(url: URL, newWindow: Bool, userClick: Bool, expected: WebNavigation)] = [
            (session, false, false, .allow),
            (external, false, true, .openExternally(external)),
            (file, false, true, .cancel),
            (session, true, false, .openExternally(session)),
        ]
        for entry in cases {
            XCTAssertEqual(
                WebHostPolicy.decide(entry.url, origin: origin, newWindow: entry.newWindow, userClick: entry.userClick),
                entry.expected,
                "\(entry.url), newWindow: \(entry.newWindow), userClick: \(entry.userClick)"
            )
        }
        let page = try XCTUnwrap(URL(string: "https://chief.example.ts.net"))
        XCTAssertTrue(WebHostPolicy.grantsMicrophone(origin: page, base: origin, mainFrame: true, microphoneOnly: true))
        XCTAssertFalse(WebHostPolicy.grantsMicrophone(origin: page, base: origin, mainFrame: true, microphoneOnly: false))
        XCTAssertFalse(WebHostPolicy.grantsMicrophone(origin: page, base: origin, mainFrame: false, microphoneOnly: true))
        XCTAssertFalse(WebHostPolicy.grantsMicrophone(origin: external, base: origin, mainFrame: true, microphoneOnly: true))
        XCTAssertTrue(WebHostPolicy.showsRail(compactHeight: false, phone: true, width: 874, height: 402, trailingInset: 0))
        XCTAssertTrue(WebHostPolicy.showsRail(compactHeight: true, phone: true, width: 0, height: 0, trailingInset: 0))
        XCTAssertTrue(WebHostPolicy.showsRail(compactHeight: false, phone: true, width: 466, height: 678, trailingInset: 48))
        XCTAssertFalse(WebHostPolicy.showsRail(compactHeight: false, phone: true, width: 402, height: 874, trailingInset: 0))
        XCTAssertFalse(WebHostPolicy.showsRail(compactHeight: false, phone: false, width: 1194, height: 834, trailingInset: 0))
        XCTAssertFalse(WebHostPolicy.showsRail(compactHeight: true, phone: false, width: 600, height: 320, trailingInset: 48))
        let empty = ComposerState(visible: true, micAvailable: true)
        XCTAssertEqual(WebHostPolicy.railButtons(ComposerState(visible: false), keyboard: true), RailButtons(settings: true, attach: false, primary: .none))
        XCTAssertEqual(WebHostPolicy.railButtons(empty, keyboard: false), RailButtons(settings: false, attach: true, primary: .mic))
        XCTAssertEqual(WebHostPolicy.railButtons(ComposerState(visible: true, hasText: true, micAvailable: true), keyboard: false),
                       RailButtons(settings: false, attach: true, primary: .send))
        XCTAssertEqual(WebHostPolicy.railButtons(empty, keyboard: true), RailButtons(settings: false, attach: true, primary: .send))
        XCTAssertEqual(WebHostPolicy.railButtons(ComposerState(visible: true, hasText: true, micAvailable: true, micState: .recording), keyboard: true),
                       RailButtons(settings: false, attach: true, primary: .mic))
        let zoomed = ComposerState(visible: true, micAvailable: true, zoomed: true)
        XCTAssertEqual(WebHostPolicy.railButtons(zoomed, keyboard: false), RailButtons(settings: false, attach: true, primary: .mic, back: true))
        XCTAssertEqual(WebHostPolicy.railButtons(zoomed, keyboard: true), RailButtons(settings: false, attach: true, primary: .send))
    }

    /// A cold launch on a tailnet page, stage by stage; a dev page skips the tailnet.
    func testWorkspaceStage() {
        func stage(_ t: TailnetState, proxy: Bool = true, resolved: Bool = false, failure: String? = nil, loaded: Bool = false) -> WorkspaceStage {
            WebHostPolicy.stage(tailnet: t, usesProxy: proxy, resolved: resolved, failure: failure, loaded: loaded)
        }
        XCTAssertEqual(stage(.starting).label, "Connecting to tailnet…")
        XCTAssertEqual(stage(.running).label, "Starting local proxy…")
        XCTAssertEqual(stage(.running, resolved: true).label, "Loading workspace…")
        XCTAssertEqual(stage(.running, resolved: true, loaded: true), .ready)
        XCTAssertEqual(stage(.starting, proxy: false), .startingProxy)
        XCTAssertEqual(stage(.needsLogin, resolved: true, failure: "the tailnet is not connected").label, "Sign in to Tailscale")
        XCTAssertEqual(stage(.error, resolved: true, failure: "the tailnet is not connected"), .failed("the tailnet is not connected"))
        XCTAssertEqual(stage(.running, resolved: true, failure: "Could not connect to the server.").label,
                       "Could not connect to the server.")
    }
}
