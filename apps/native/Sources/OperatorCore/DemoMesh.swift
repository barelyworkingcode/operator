import Foundation

extension MockPage {
    /// A small mesh to draw: a chief; posts (a topic with a lead and workers, a lead-less briefing, a quiet topic) with their
    /// logs; a question, an ask, a shell. With `OP_APP_DEMO_RUNNING=1` in the environment, also one item of each `OutsideWork` kind;
    /// with `OP_APP_DEMO_SUMMARY=1`, a summary of the Login form and a node without a summarizer for the Release notes.
    public static func demo() async -> MockPage {
        let now = Date()
        let ago = { (s: TimeInterval) in WireTime.format(now.addingTimeInterval(-s)) }
        let running = ProcessInfo.processInfo.environment["OP_APP_DEMO_RUNNING"] == "1"
        let summary = ProcessInfo.processInfo.environment["OP_APP_DEMO_SUMMARY"] == "1"
        let page = MockPage(nodes: [
            NodeInfo(name: "local", kind: "local", os: "darwin", online: true, roles: ["chief", "page"]),
            NodeInfo(name: "op-box1", kind: "node", os: "linux", online: true, lastSeen: ago(5)),
            NodeInfo(name: "op-box1-w3", kind: "container", os: "linux", online: true, lastSeen: ago(5), parent: "op-box1"),
            NodeInfo(name: "op-win", kind: "node", os: "windows", online: false, lastSeen: ago(7200)),
        ])
        var chief = SessionRow(name: "chief", state: .idle, tool: "claude", title: "Chief of staff",
                               lastLine: "Two topics open; `pm-login` needs you.", role: "chief", since: ago(120))
        chief.lastMessageAt = ago(120)
        await page.add(chief,
                       entries: [
                           TranscriptEntry(n: 1, kind: "user", text: "What's open today?", from: "local/operator", role: "operator"),
                           TranscriptEntry(n: 2, kind: "tool", text: "Audit open topics and pending asks", tool: "Agent", callID: "call-demo-chief", subagent: "Explore"),
                           TranscriptEntry(n: 3, kind: "tool", text: "op topic ls && op asks", tool: "Bash", callID: "call-demo-chief-1", parent: "call-demo-chief"),
                           TranscriptEntry(n: 4, kind: "assistant", text: "Found 2 open topics (`Login form`, `Release notes`) and 1 pending ask (`op release add`).", parent: "call-demo-chief"),
                           TranscriptEntry(n: 5, kind: "assistant", text: "Two topics are open:\n\n- **Login form** (`1a2b3c`): w1 is fixing validation, PM is waiting on your call about the branch.\n- **Release notes** (AB#7): drafted, stalled.\n\nOne ask is pending: `op release add`."),
                       ])
        var pm = SessionRow(name: "pm-login", state: .needsYou, tool: "claude", title: "Login form: PM",
                            lastLine: "Which branch should the **login** fix go to: `main` or `release`?", role: "chief", topic: "1a2b3c4d-5e6f70",
                            leadOf: "1a2b3c4d-5e6f70", since: ago(300))
        if running { pm.waiting = WaitInfo(until: ago(-1260), what: "Release pipeline run 412", since: ago(2340)) }
        await page.add(pm,
                       entries: [
                           TranscriptEntry(n: 1, kind: "user", text: "The login form rejects `+` in emails. Get it fixed.", from: "local/operator", role: "operator"),
                           TranscriptEntry(n: 2, kind: "tool", text: "op send w1 \"Fix the email validation on the login form.\"", tool: "Bash"),
                           TranscriptEntry(n: 3, kind: "result", text: "sent to op-box1/w1"),
                           TranscriptEntry(n: 4, kind: "marker", text: "/compact"),
                           TranscriptEntry(n: 5, kind: "assistant", text: "Workers w1 and w2 are on it. I need one decision."),
                       ])
        await page.ask(SessionRef(node: "local", name: "pm-login"), id: "q-000002",
                       question: "Which branch should the login fix (AB#8) land on?", recommendation: "main, behind the flag")
        var w1 = SessionRow(name: "w1", state: .busy, tool: "claude", title: "Fix the login form validation",
                            lastLine: "Bash: go test ./internal/page/...", topic: "1a2b3c4d-5e6f70", since: ago(40))
        w1.model = "claude-sonnet-5-5"
        await page.add(w1, node: "op-box1",
                       entries: [
                           TranscriptEntry(n: 1, kind: "user", text: "Fix the email validation on the login form.", from: "local/pm-login", role: "chief"),
                           TranscriptEntry(n: 2, kind: "tool", text: "Read: internal/page/static/signin.js", tool: "Read"),
                           TranscriptEntry(n: 3, kind: "assistant", text: """
                               The check rejects `+` in the local part. Fixing it and adding a test.

                               ## Disk report

                               - **It is freeing space:** the test run left old builds behind.
                                 - The newest build stays.

                               > Ask before you empty a folder.

                               ---

                               | Folder | Size now | What's in it |
                               |---|---:|---|
                               | `~/Pictures` | 41 GB | Photos and screen recordings from the sign-in tests, most of them older than a year |
                               | [Downloads](https://example.com/downloads) | **9 GB** | Installers |
                               """),
                           TranscriptEntry(n: 4, kind: "tool", text: "Bash: go test ./internal/page/...", tool: "Bash"),
                       ])
        await page.add(SessionRow(name: "w2", state: .stalled, tool: "codex", title: "Screenshot the sign-in page",
                                  lastLine: "Bash: npx playwright test", topic: "1a2b3c4d-5e6f70", since: ago(1000)),
                       node: "op-box1-w3")
        var dev = SessionRow(name: "dev", state: .idle, tool: "claude", title: "Check the sign-in page",
                             lastLine: "The `+` case passes on the sign-in page.", topic: "1a2b3c4d-5e6f70", since: ago(600))
        dev.agent = "Dev"
        if running {
            dev.run = RunInfo(command: "go test -count=1 -timeout 20m -run 'TestSignIn|TestSignInPlus|TestSignInDomain' ./internal/page/... ./internal/session/...",
                              since: ago(900), endedAt: ago(240))
        }
        await page.add(dev, node: "op-box1",
                       entries: [
                           TranscriptEntry(n: 1, kind: "user", text: "Check the `+` case on the sign-in page.", from: "local/pm-login", role: "chief"),
                           TranscriptEntry(n: 2, kind: "assistant", text: "The `+` case passes on the sign-in page."),
                       ])
        var notes = SessionRow(name: "notes", state: .stalled, tool: "claude", title: "Draft release notes",
                               lastLine: "Draft is in docs/RELEASE.md.", since: ago(5400))
        notes.context = ContextFill(used: 43279, window: 200_000, percent: 21.6, model: "claude-sonnet-5-5")
        notes.cache = CacheClock(tier: "1h", ttlS: 3600, at: ago(600), expiresAt: WireTime.format(now.addingTimeInterval(3000)), readPct: 77.2)
        notes.effort = "high"
        notes.leadOf = "00000000-0000b2"
        notes.turns = 6
        if running { notes.waiting = WaitInfo(until: ago(240), what: "Review of the release notes", since: ago(2940)) }
        let drafted = "#7, AB#8, PR #9 and widgets#12 are in the draft; `#4` is an example.\n\n```\nmake notes\n\n#5 stays plain\n```"
        await page.add(notes, entries: [TranscriptEntry(n: 1, kind: "assistant", text: drafted)])
        var shell = SessionRow(name: "shell-1", state: .running, tool: "shell", title: "shell", lastLine: "mock$",
                               terminal: true, since: ago(60))
        if running { shell.run = RunInfo(command: "sleep 600", since: ago(300)) }
        await page.add(shell, node: "op-box1",
                       ring: "\u{1b}[1mop-box1\u{1b}[0m (mock shell)\r\nType; Enter answers with a prompt.\r\n\u{1b}[32mmock\u{1b}[0m$ ")
        await page.add(SessionRow(name: "old-1", state: .exited, tool: "claude", title: "Bump Go to 1.25", since: ago(86400 * 2)))
        await page.addAsk(Ask(id: "a-1f9c02ab", session: "chief", command: "op release add",
                              effect: "publishes build 0.42.0; nodes that pull from the chief upgrade themselves",
                              askedAt: ago(90)))
        let unix = { (s: TimeInterval) in Int64(now.addingTimeInterval(s).timeIntervalSince1970) }
        await page.setUsage([
            UsageReading(tool: "claude", label: "Claude", windows: [
                UsageWindow(name: "five_hour", label: "5 hr", used: 42, resetsAt: unix(7300)),
                UsageWindow(name: "seven_day", label: "7 day", used: 83, resetsAt: unix(86400 * 3)),
            ], takenAt: unix(-60)),
            UsageReading(tool: "codex", label: "Codex", windows: [
                UsageWindow(name: "five_hour", label: "5 hr", used: 12, resetsAt: unix(3600)),
            ], takenAt: unix(-120)),
        ])
        var login = TopicRecord(id: "1a2b3c4d-5e6f70", title: "Login form", lead: "pm-login", createdAt: ago(3600), bumpedAt: ago(300))
        login.participants = ["op-box1/w1", "op-box1-w3/w2", "op-box1/dev"].map { TopicParticipant(session: $0) }
        await page.addTopic(login)
        await page.logMessage(topic: "1a2b3c4d-5e6f70", from: "operator", text: "The login form rejects `+` in emails. Get it fixed.", at: now.addingTimeInterval(-3600))
        await page.logMessage(topic: "1a2b3c4d-5e6f70", from: "op-box1/dev", fromSession: "op-box1/dev", toSession: "operator",
                              text: "The `+` case passes on the sign-in page.\n\nWhat changed: the email check in `signin.js` used a pattern that stopped at the first `+` in the local part, so addresses like `ann+news@example.com` failed before they reached the server. The pattern now accepts `+`, `.` and `-` anywhere in the local part and still refuses spaces and a missing domain. I added three cases to the sign-in test: a plain address, one with `+news`, and one with a trailing dot, which is still refused. The server-side check already allowed `+`, so nothing changed there. The full test run passed in 41 s.\n\nBranch: `fix/login-plus`.", entries: TopicEntries(first: 1, last: 2),
                              at: now.addingTimeInterval(-600))
        if summary {
            await page.logMessage(topic: "1a2b3c4d-5e6f70", from: "op-box1/dev", fromSession: "op-box1/dev", toSession: "local/pm-login",
                                  text: "DONE check the `+` case\n\nThe sign-in page takes `ann+news@example.com`. I checked it with the plus-address fixture.",
                                  at: now.addingTimeInterval(-500))
            await page.logMessage(topic: "1a2b3c4d-5e6f70", from: "op-box1/w1", fromSession: "op-box1/w1", toSession: "local/pm-login",
                                  text: "The validation fix is in. One test is left to write.", at: now.addingTimeInterval(-400))
            await page.logMessage(topic: "1a2b3c4d-5e6f70", from: "local/pm-login", fromSession: "local/pm-login", toSession: "op-box1/w1",
                                  text: "Accepted. Write the last test, then send me the result.", at: now.addingTimeInterval(-350))
            await page.setSummary(topic: "1a2b3c4d-5e6f70", TopicSummary(state: "ok", lines: [
                SummaryLine(n: 3, from: "op-box1/dev", text: "I checked the + case and it passes."),
                SummaryLine(n: 4, from: "op-box1/w1", text: "Fixing the + check, one test to go."),
                SummaryLine(n: 5, from: "local/pm-login", text: "Accepted, please write the last test."),
                SummaryLine(n: 7, text: "Merged."),
            ]))
            await page.setSummary(topic: "00000000-0000b2", TopicSummary(state: "none", lines: []))
        }
        await page.logMessage(topic: "1a2b3c4d-5e6f70", from: "local/pm-login", fromSession: "pm-login",
                              text: "Workers w1 and w2 are on it. I need one decision.", at: now.addingTimeInterval(-300))
        await page.logMessage(topic: "1a2b3c4d-5e6f70", from: "local/pm-login", fromSession: "pm-login",
                              text: "Which branch should the **login** fix go to: `main` or `release`?", at: now.addingTimeInterval(-240))
        await page.addTopic(TopicRecord(id: "00000000-0000b1", title: "Chief · Morning briefing", createdAt: ago(1800)),
                            post: "**Morning briefing**\n\n- Login form: one decision waits on you.\n- Release notes: drafted.\n- Quotas: Claude 7 day at 83%.\n\n<details><summary>Build log</summary>\n\nall green\n</details>",
                            from: "local/chief")
        await page.addTopic(TopicRecord(id: "00000000-0000b2", title: "Release notes", lead: "notes", project: "app", issue: 7, createdAt: ago(7200)))
        await page.logMessage(topic: "00000000-0000b2", from: "operator", text: "Draft the release notes for 0.42.0.", at: now.addingTimeInterval(-7200))
        await page.logMessage(topic: "00000000-0000b2", from: "local/notes", fromSession: "notes", text: drafted, at: now.addingTimeInterval(-5400))
        await page.addTopic(TopicRecord(id: "00000000-0000b3", title: "Ship 0.41.0", status: "done", createdAt: ago(11 * 86400), closedAt: ago(10 * 86400), bumpedAt: ago(10 * 86400)))
        await page.logMessage(topic: "00000000-0000b3", from: "operator", text: "Tag and ship 0.41.0.", at: now.addingTimeInterval(-11 * 86400))
        await page.addProject(ProjectInfo(name: "app", dir: "/src/app", tool: "claude",
                                          issueURL: "https://dev.azure.com/acme/app/_workitems/edit/{number}"))
        await page.addProject(ProjectInfo(name: "widgets", dir: "/src/widgets", tool: "claude",
                                          issueURL: "https://github.com/acme/widgets/issues/{number}"))
        await page.setChiefIssueURL("https://github.com/acme/ops/issues/{number}")
        await page.addGoal(Goal(id: "g-1", text: "Ship the native app preview", createdAt: ago(86400 * 2 + 60)))
        await page.addGoal(Goal(id: "g-2", text: "Check the sign-in page on every phone and tablet, in portrait and landscape, before the release goes out", createdAt: ago(3600 * 3 + 60)))
        await page.addRefusal(Refusal(at: ago(300), caller: "worker w1", method: "release.add", target: "0.42.0", outcome: "refused"))
        await page.openMockup(slug: "inbox-card", title: "Inbox card")
        return page
    }
}

extension MockPage {
    /// A big mesh for timing: `sessions` rows over four nodes, 20 topics and 8 projects, every sixth one waiting
    /// on a question; and `local/big`, an idle chat holding `entries` entries (user, Markdown replies, tool calls).
    public static func large(sessions: Int = 200, entries: Int = 5000) async -> MockPage {
        let names = ["local", "op-box1", "op-box2", "op-box3"]
        let page = MockPage(nodes: names.map { NodeInfo(name: $0, kind: $0 == "local" ? "local" : "node", online: true) })
        let states: [SessionState] = [.idle, .busy, .needsYou, .stalled, .running, .exited]
        for i in 0..<sessions {
            let state = states[i % states.count]
            let qs = state == .needsYou ? [Question(id: "q\(i)", question: "Ship change \(i)?", recommendation: "yes")] : []
            var row = SessionRow(name: "w\(i)", state: state, tool: i % 5 == 0 ? "codex" : "claude",
                                 title: "Worker \(i): task \(i % 37)", lastLine: "step \(i)", questions: qs,
                                 topic: "t\(i % 20)", since: WireTime.format(Date(timeIntervalSince1970: 1_800_000_000 + Double(i))))
            row.project = "p\(i % 8)"
            await page.add(row, node: names[i % names.count])
        }
        await page.add(SessionRow(name: "big", state: .idle, tool: "claude", title: "A long conversation"),
                       entries: (1...max(entries, 1)).map(Self.bigEntry))
        return page
    }

    static func bigEntry(_ n: Int) -> TranscriptEntry {
        switch n % 3 {
        case 1:
            return TranscriptEntry(n: n, kind: "user", text: "Message \(n): what changed?", from: "local/operator", role: "operator")
        case 2:
            return TranscriptEntry(n: n, kind: "assistant", text: """
                ## Step \(n)

                Changed **three** files:

                - `Sources/A.swift`: the loop
                - `Sources/B.swift`: a guard

                ```swift
                let x = \(n)
                print(x)
                ```
                """)
        default:
            return TranscriptEntry(n: n, kind: "tool", text: "ls -l Sources\nA.swift\nB.swift", tool: "Bash")
        }
    }
}
