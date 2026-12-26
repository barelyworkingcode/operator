import Foundation
import XCTest
@testable import OperatorCore

@MainActor
final class IssueLinksTests: XCTestCase {
    let item = "https://dev.azure.com/acme/app/_workitems/edit/"
    let widget = "https://github.com/acme/widgets/issues/"
    let ops = "https://github.com/acme/ops/issues/"

    var links: IssueLinks {
        IssueLinks(templates: ["app": item + "{number}", "widgets": widget + "{number}", "bare": ""], chief: ops + "{number}")
    }

    /// Each reference of `text` that links, as `<reference> <address>`.
    func found(_ text: String, _ context: String?, _ links: IssueLinks? = nil) -> [String] {
        (links ?? self.links).matches(in: text, context: context).map { "\(text[$0.0]) \($0.1.absoluteString)" }
    }

    func eventually(_ what: String, timeout: Double = 5, _ cond: () async -> Bool) async {
        let end = Date().addingTimeInterval(timeout)
        while !(await cond()) {
            if Date() > end { return XCTFail("timed out waiting for \(what)") }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
    }

    // MARK: the Azure DevOps app's address

    func testAppURLSwapsOnlyTheScheme() {
        for (web, app) in [
            (item + "7", "devopstogo://dev.azure.com/acme/app/_workitems/edit/7"),
            ("HTTPS://Dev.Azure.com/acme/My%20App/_workitems/edit/12", "devopstogo://Dev.Azure.com/acme/My%20App/_workitems/edit/12"),
            ("https://dev.azure.com/acme/a%2Fb/_workitems/edit/3", "devopstogo://dev.azure.com/acme/a%2Fb/_workitems/edit/3"),
        ] {
            XCTAssertEqual(WorkItemLink.appURL(URL(string: web)!)?.absoluteString, app, web)
        }
    }

    func testAppURLRefusesEveryOtherForm() {
        for s in [
            "http://dev.azure.com/acme/app/_workitems/edit/7", "https://example.com/acme/app/_workitems/edit/7",
            "https://dev.azure.com.example.com/acme/app/_workitems/edit/7", "https://acme.visualstudio.com/app/_workitems/edit/7",
            "https://me@dev.azure.com/acme/app/_workitems/edit/7", "https://me:pw@dev.azure.com/acme/app/_workitems/edit/7",
            "https://dev.azure.com:443/acme/app/_workitems/edit/7", item + "7?view=1", item + "7?", item + "7#top", item + "7#",
            item + "7/", item, item + "x7", item + "+7", item + "-7", item + "%37", item + "٧", item + "99999999999999999999",
            "https://dev.azure.com//app/_workitems/edit/7", "https://dev.azure.com/acme//_workitems/edit/7",
            "https://dev.azure.com/acme/_workitems/edit/7", "https://dev.azure.com/acme/app/_workItems/edit/7",
            "https://dev.azure.com/acme/app/_workitems/edit/7/8", "https://dev.azure.com/acme/app/_git/app/pullrequest/7",
        ] {
            guard let url = URL(string: s) else { XCTFail("no URL from \(s)"); continue }
            XCTAssertNil(WorkItemLink.appURL(url), s)
        }
    }

    // MARK: references

    func testAzureDevOpsContext() {
        XCTAssertEqual(found("#7 AB#8 ab#9 widgets#12 nosuch#3", "app"),
                       ["#7 \(item)7", "AB#8 \(item)8", "ab#9 \(item)9", "widgets#12 \(widget)12"])
        XCTAssertEqual(found("PR #9, pull request #10, Pull Request  #11, pr\n#12, (PR #13)", "app"), [])
        XCTAssertEqual(found("spr #9 PR: #10 PR widgets#11", "app"), ["#9 \(item)9", "#10 \(item)10", "widgets#11 \(widget)11"])
    }

    func testGitHubContext() {
        XCTAssertEqual(found("#7 PR #9 AB#8 App#3 WIDGETS#4", "widgets"),
                       ["#7 \(widget)7", "#9 \(widget)9", "App#3 \(item)3", "WIDGETS#4 \(widget)4"])
    }

    func testAProjectNamedAbTakesItsReferences() {
        let ab = "https://github.com/acme/ab/issues/"
        XCTAssertEqual(found("AB#8 #7", "app", IssueLinks(templates: ["app": item + "{number}", "ab": ab + "{number}"])), ["AB#8 \(ab)8", "#7 \(item)7"])
        XCTAssertEqual(found("AB#8 #7", "app", IssueLinks(templates: ["app": item + "{number}", "ab": ""])), ["#7 \(item)7"],
                       "a project named ab with no address keeps AB#8 plain")
    }

    func testContextNamesWhoseIssues() {
        XCTAssertEqual(found("#7 operator-chief#8", nil), ["#7 \(ops)7", "operator-chief#8 \(ops)8"])
        XCTAssertEqual(found("#7", "Widgets"), ["#7 \(widget)7"], "any case")
        for none in ["bare", "nosuch", ""] {
            XCTAssertEqual(found("#7 AB#8 widgets#9 bare#1", none), ["widgets#9 \(widget)9"], "context '\(none)' never falls back to the chief's")
        }
        XCTAssertEqual(found("operator-chief#8", nil, IssueLinks(templates: ["operator-chief": widget + "{number}"], chief: ops + "{number}")),
                       ["operator-chief#8 \(widget)8"], "a project of that name wins")
        XCTAssertEqual(found("AB#8 PR #9 #7", nil, IssueLinks(chief: item + "{number}")), ["AB#8 \(item)8", "#7 \(item)7"], "the chief's own repo on Azure DevOps")
        XCTAssertEqual(found("#7 widgets#8", nil, IssueLinks()), [])
    }

    func testEdges() {
        XCTAssertEqual(found("#7,#8 (#9) \"#10\".\n#11", "widgets").map { $0.split(separator: " ")[0] }, ["#7", "#8", "#9", "#10", "#11"])
        for plain in ["#0", "#07", "#12345678", "#7a", "#7_", "##7", "a/b#7", "x.y#7", "_#7", "-#7", "&#x27;", "# 7", "#12…", "widgets#1…"] {
            XCTAssertEqual(found(plain, "widgets"), [], plain)
        }
        XCTAssertEqual(found("#1234567", "widgets"), ["#1234567 \(widget)1234567"])
        XCTAssertEqual(found("https://example.com/?id=#13 HTTP://example.com/(#14 #7", "widgets"), ["#7 \(widget)7"], "inside an address")
        XCTAssertEqual(found("👩‍💻 é #7", "widgets"), ["#7 \(widget)7"])
    }

    func testFencedLinesStayPlain() {
        XCTAssertEqual(found("#1\n```swift\n#2\n~~~\n#3\n```\n#4\n~~~\n#5\n```\n#6", "widgets").map { $0.split(separator: " ")[0] }, ["#1", "#4"])
        XCTAssertEqual(found("````\n#1\n```\n#2\n````\n#3", "widgets").map { $0.split(separator: " ")[0] }, ["#3"], "a shorter run does not close")
        XCTAssertEqual(found("```x``` #5\n#6", "widgets").map { $0.split(separator: " ")[0] }, ["#5", "#6"], "inline code is no fence")
        let parts = MeshStore.paragraphs("a #1\n\n```\nb\n\n#2\n\nc\n```\n\nd #3")
        XCTAssertEqual(parts, ["a #1", "```\nb\n\n#2\n\nc\n```", "d #3"])
    }

    #if canImport(Darwin)
    func testLinkedKeepsCodeAndLinksAsTheyAre() throws {
        let options = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        let a = try AttributedString(markdown: "👩‍💻 #7 `#4` [x #5](https://example.com/a) **AB#8** **PR** #11 `x`#6 <b>#12</b>", options: options)
        let out = links.linked(a, context: "app")
        XCTAssertEqual(String(out.characters), String(a.characters), "the text is unchanged")
        let got = out.runs.filter { $0.link != nil }.map { "\(String(out[$0.range].characters)) \($0.link!.absoluteString)" }
        XCTAssertEqual(got, ["#7 \(item)7", "x #5 https://example.com/a", "AB#8 \(item)8", "#12 \(item)12"])
        XCTAssertEqual(links.linked(a, context: ""), a)
    }
    #endif

    // MARK: the store

    func testDecodesTheProjectList() throws {
        let wire = #"{"node":"local","chief_issue_url":"\#(ops){number}","projects":[{"name":"app","dir":"/src/app","tool":"claude","git":true,"issue_url":"\#(item){number}"},{"name":"bare","dir":"/src/bare","tool":"claude"}]}"#
        let r = try JSONDecoder.op.decode(ProjectsResult.self, from: Data(wire.utf8))
        XCTAssertEqual(r.chiefIssueURL, ops + "{number}")
        XCTAssertEqual(r.projects.map(\.issueURL), [item + "{number}", nil])
        XCTAssertNil(try JSONDecoder.op.decode(ProjectsResult.self, from: Data(#"{"projects":[]}"#.utf8)).chiefIssueURL)
    }

    func testStoreReadsTheLinksOncePerConnection() async {
        let page = await MockPage.demo()
        let net = LinkNet(page)
        let store = MeshStore(connector: net)
        defer { store.stop() }
        let reads = { await page.received.filter { $0.contains("\"project.ls\"") }.count }
        XCTAssertEqual(store.issueLinks, IssueLinks())
        store.start()
        await eventually("the links") { store.issueLinks.templates.count == 2 && store.row(SessionRef(node: "local", name: "notes")) != nil && !store.topics.isEmpty }
        XCTAssertEqual(store.issueLinks.chief, ops + "{number}")
        let ps = await page.received.filter { $0.contains("\"ps\"") }.count
        store.refresh(node: "local")
        await eventually("another ps") { await page.received.filter { $0.contains("\"ps\"") }.count > ps }
        var n = await reads()
        XCTAssertEqual(n, 1, "a refresh does not read them again")

        // whose issues each Thread names
        XCTAssertNil(store.issueContext(SessionRef(node: "local", name: "chief")))
        XCTAssertEqual(store.issueContext(SessionRef(node: "local", name: "notes")), "app")
        XCTAssertNil(store.issueContext(SessionRef(node: "local", name: "pm-login")), "a topic without a project")
        XCTAssertEqual(store.issueContext(SessionRef(node: "local", name: "gone")), "")
        XCTAssertEqual(store.issueContext(topic: "not-loaded"), "")

        let held = store.issueLinks
        await page.setChiefIssueURL(nil)
        net.drop()
        await eventually("lost") { if case .lost = store.connection { true } else { false } }
        XCTAssertEqual(store.issueLinks, held, "kept while the page is away")
        await eventually("read again on the new connection") { store.issueLinks.chief == nil }
        n = await reads()
        XCTAssertEqual(n, 2)
        XCTAssertNil(store.lastError)
    }
}

/// Connects to a mock page and can drop the newest socket.
private final class LinkNet: FrameConnector, @unchecked Sendable {
    let page: MockPage
    private var last: MockConnection?
    var label: String { "link net" }

    init(_ page: MockPage) { self.page = page }

    func connect() async throws -> FrameConnection {
        let c = await page.connect()
        await c.open()
        last = c
        return c
    }

    func drop() { last?.drop() }
}
