#if os(iOS) && canImport(SwiftUI)
import SwiftUI
import OperatorCore

/// One session's conversation: the user and assistant messages, the sends not yet in the transcript, the open question.
/// A topic lead's reply goes to `chief` in its topic, so a hibernated lead wakes for it.
struct NativeThread: View {
    @Environment(AppModel.self) private var model
    let ref: SessionRef
    let shell: ShellState
    let inspect: () -> Void
    let quote: (PostQuote) -> Void
    let openPost: (String) -> Void
    let openInspector: (SessionRef) -> Void
    @State private var text = ""
    @State private var images: [ImageAttachment] = []
    @State private var imageError: String?
    @State private var toWorkers: [WorkerSend] = []
    /// The last `topic.summary` answer; nil before the first one and after an error.
    @State private var summary: TopicSummary?
    @State private var summaryAsked = false
    /// The view the first `ok` answer, the switch or a reply chose: true for Summary.
    @State private var summaryChosen: Bool?
    @State private var redo = false
    @State private var redos = 0
    @AppStorage("summary.none.dismissed") private var noneDismissed = false
    @AppStorage("summary.off.dismissed") private var offDismissed = false

    private var store: MeshStore { model.store }

    /// The owner's rows in this lead's post with `text`, which a send to a worker becomes.
    private func ownerRows(_ text: String) -> Int {
        guard let topic = store.leadHistory(ref) else { return 0 }
        return store.participantRows(topic: topic).filter {
            ($0.from == nil || $0.from == "operator") && ($0.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines) == text
        }.count
    }

    /// A lead starting or in a turn.
    private var working: Bool {
        guard store.leadHistory(ref) != nil, let state = store.row(ref)?.state else { return false }
        return state == .starting || state == .busy
    }

    private var summaryLines: [SummaryLine] { summary?.state == "ok" ? summary?.lines ?? [] : [] }

    private var summaryMissing: Bool { summaryLines.contains { $0.text.isEmpty } }

    /// Summary is on screen: chosen and there to show, or its first answer is still to come.
    private var showsSummary: Bool {
        guard store.leadHistory(ref) != nil else { return false }
        return summaryAsked ? summaryChosen == true && !summaryLines.isEmpty : summaryChosen == nil
    }

    /// The hourglass: the lead or a session of its topic is in a turn, or a line is still to come.
    private var summaryBusy: Bool {
        working || !summaryAsked || summaryMissing || store.sessions.values.joined().contains {
            $0.topic == store.leadHistory(ref) && ($0.state == .starting || $0.state == .busy)
        }
    }

    /// Asks for the summary while the Thread shows: again at once while a line is missing, else every 10 s.
    private func followSummary(_ topic: String) async {
        while !Task.isCancelled {
            let again = redo
            redo = false
            let answer = await store.topicSummary(topic, redo: again)
            // A call the closing Thread cancelled says nothing about the summarizer.
            if Task.isCancelled { return }
            summary = answer
            summaryAsked = true
            if answer?.state == "ok", summaryChosen == nil { summaryChosen = summaryLines.contains { $0.from != nil } }
            if summaryLines.contains(where: { $0.from != nil && store.summaryRow($0, topic: topic) == nil }) { await store.loadTopicLogs() }
            if !summaryMissing { try? await Task.sleep(for: .seconds(10)) }
        }
    }

    private func regenerate() {
        for i in summaryLines.indices where summaryLines[i].from != nil { summary?.lines[i].text = "" }
        redo = true
        redos += 1
    }

    /// The open question and its Needs You id, unless the owner has answered it here.
    private var question: (q: Question, id: String)? {
        guard let row = store.row(ref), let q = row.latestQuestion else { return nil }
        let id = InboxItem.question(ref, row, q).id
        return shell.answered.contains(id) ? nil : (q, id)
    }

    private var entries: [TranscriptEntry] {
        (store.transcripts[ref] ?? []).filter {
            ($0.kind == "user" || $0.kind == "assistant") && ($0.text?.isEmpty == false || $0.images?.isEmpty == false)
        }
    }

    /// Changes when the post this Thread leads may have new log rows.
    private var logKey: String {
        store.leadHistory(ref).flatMap { id in store.topics.first { $0.id == id } }.map(store.postLogKey) ?? ""
    }

    /// A lead's entries with its post's participant rows put among them by time; rows older than the first entry stay out.
    private var items: [ThreadItem] {
        let es = entries
        guard let topic = store.leadHistory(ref) else { return es.map(ThreadItem.entry) }
        let start = es.first.flatMap { WireTime.parse($0.at) } ?? .distantPast
        var rows = store.participantRows(topic: topic).filter { (WireTime.parse($0.time) ?? .distantPast) >= start }[...]
        var out: [ThreadItem] = []
        for e in es {
            if let at = WireTime.parse(e.at) {
                while let r = rows.first, (WireTime.parse(r.time) ?? .distantPast) < at { out.append(.part(r)); rows.removeFirst() }
            }
            out.append(.entry(e))
        }
        return out + rows.map(ThreadItem.part)
    }

    var body: some View {
        VStack(spacing: 0) {
            // Above the scroll view, not a top inset: content scrolled under the Inspector pill takes its taps.
            header
            if store.leadHistory(ref) != nil, !shell.composing { summaryBar }
            if showsSummary, let topic = store.leadHistory(ref) {
                SummaryList(lines: summaryLines.filter { !$0.text.isEmpty }, topic: topic, busy: summaryBusy)
            } else {
                messages
            }
            // Below the scroll view, not a bottom inset: a transcript already loaded opens with its end under an inset.
            // The priority takes height from the messages, not from the open question, while the keyboard is up.
            composer.layoutPriority(1)
        }
        .onAppear { store.opened(ref) }
        .onDisappear {
            store.closed(ref)
            shell.composing = false
        }
        .task { await store.loadTranscript(ref) }
        .task(id: logKey) { if store.leadHistory(ref) != nil { await store.loadTopicLogs() } }
        .task(id: [store.leadHistory(ref) ?? "", String(redos)]) { if let topic = store.leadHistory(ref) { await followSummary(topic) } }
        .environment(\.issueLinks, IssueLinkScope(links: store.issueLinks, context: store.issueContext(ref)))
    }

    private var messages: some View {
        ScrollView {
            let topic = store.leadHistory(ref)
            // Not lazy: after a rotation a lazy stack leaves drawn rows out of the accessibility tree.
            VStack(alignment: .leading, spacing: 14) {
                ForEach(items) { item in
                    switch item {
                    case .part(let l):
                        if let topic { PartRow(line: l, topic: topic, open: openInspector) }
                    case .entry(let e):
                        if let topic {
                            let sender = store.threadSender(e, topic: topic)
                            SenderRow(sender: sender) { SenderName(sender: sender) } content: { entryBody(e) }
                                .accessibilityElement(children: .contain)
                                .accessibilityIdentifier("thread.entry")
                        } else {
                            entryBody(e)
                        }
                    }
                }
                ForEach(store.pending[ref] ?? []) { p in
                    if topic != nil { OwnerRow { pendingBody(p) } } else { pendingBody(p) }
                }
                ForEach(toWorkers.filter { ownerRows($0.text) <= $0.seen }) { w in
                    OwnerRow { Text(w.text).italic().foregroundStyle(.secondary).accessibilityIdentifier("thread.pending") }
                }
                if working { WorkingIndicator() }
            }
            .padding()
        }
        .defaultScrollAnchor(.bottom)
    }

    /// The switch and Regenerate, or why there is no summary. Nothing without an answer or lines, or once dismissed.
    @ViewBuilder private var summaryBar: some View {
        switch summary?.state {
        case "ok" where !summaryLines.isEmpty:
            barRow {
                Picker("Topic view", selection: Binding { showsSummary } set: { summaryChosen = $0 }) {
                    Text("Summary").tag(true)
                    Text("Full thread").tag(false)
                }
                .pickerStyle(.segmented)
                .accessibilityIdentifier("summary.view")
            } button: { redoButton.disabled(summaryMissing) }
        case "none" where !noneDismissed:
            barRow { note(Text("Summaries are not set up on this node.")) } button: { dismissButton { noneDismissed = true } }
        case "off" where !offDismissed:
            barRow { note(Text("Summaries are off for this project.")) } button: { dismissButton { offDismissed = true } }
        case "down":
            barRow {
                note(Text("\(Image(systemName: "exclamationmark.triangle")) The summarizer is not answering."))
            } button: { redoButton.disabled(true) }
        default: EmptyView()
        }
    }

    private func barRow(@ViewBuilder _ content: () -> some View, @ViewBuilder button: () -> some View) -> some View {
        HStack(spacing: 12) {
            content()
            button()
        }
        .frame(minHeight: 44)
        .padding(.horizontal)
    }

    private func note(_ text: Text) -> some View {
        text.font(.footnote).foregroundStyle(.secondary).frame(maxWidth: .infinity, alignment: .leading).accessibilityIdentifier("summary.note")
    }

    private var redoButton: some View { barButton("Regenerate", "arrow.clockwise", id: "summary.redo", action: regenerate) }

    private func dismissButton(_ action: @escaping () -> Void) -> some View { barButton("Dismiss", "xmark", id: "summary.dismiss", action: action) }

    private func barButton(_ label: String, _ icon: String, id: String, action: @escaping () -> Void) -> some View {
        Button(action: action) { Image(systemName: icon).frame(width: 44, height: 44).contentShape(Circle()) }
            .buttonStyle(.plain)
            .foregroundStyle(.secondary)
            .glass(in: Circle())
            .accessibilityLabel(label)
            .accessibilityIdentifier(id)
    }

    private func entryBody(_ e: TranscriptEntry) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            if let t = e.text, !t.isEmpty {
                if let topic = store.leadTopic(ref) {
                    QuotableText(post: topic, text: t, quote: quote)
                } else if rootChief {
                    QuotableText(post: nil, text: t) { quoteInReply($0.text) }
                } else {
                    NativeMarkdown(text: t).frame(maxWidth: .infinity, alignment: .leading)
                }
            }
            if let imgs = e.images, !imgs.isEmpty { EntryImagesView(ref: ref, images: imgs) }
            if let q = e.quote { quoteBlock(q) }
        }
        .foregroundStyle(e.kind == "user" ? .secondary : .primary)
    }

    /// The chief's own Thread, opened on the alias `chief` or on its real name.
    private var rootChief: Bool {
        if ref == VoiceSession.chief { return true }
        guard let row = store.row(ref) else { return false }
        return row.role == "chief" && (row.leadOf ?? "").isEmpty
    }

    /// Adds `passage` to the reply as a Markdown quote. The chief's messages are in no post, so `topic.new` cannot quote them.
    private func quoteInReply(_ passage: String) {
        let lines = passage.split(separator: "\n", omittingEmptySubsequences: false).map { "> \($0)" }
        text += (text.isEmpty ? "" : "\n\n") + lines.joined(separator: "\n") + "\n\n"
        shell.composing = true
    }

    private func pendingBody(_ p: PendingSend) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            if !p.text.isEmpty { Text(p.text).italic().foregroundStyle(.secondary) }
            if !p.images.isEmpty { PendingImagesView(images: p.images) }
        }
    }

    /// The header: the topic's title on a lead's Thread, else the session's title.
    private var title: String {
        let t = store.leadHistory(ref).flatMap { id in store.topics.first { $0.id == id }?.title } ?? ""
        return t.isEmpty ? store.row(ref)?.displayTitle ?? ref.name : t
    }

    private var header: some View {
        HStack {
            Text(title).font(.headline).lineLimit(1).accessibilityIdentifier("thread.title")
            Spacer()
            Button(action: inspect) {
                Text("Inspector").font(.subheadline).padding(.horizontal, 12).padding(.vertical, 6).contentShape(Capsule())
            }
            .buttonStyle(.plain)
            .glass(in: Capsule())
            .accessibilityIdentifier("thread.inspector")
        }
        .padding(.horizontal)
        .padding(.vertical, 6)
    }

    /// The passage a new post quoted; a tap opens the post it came from.
    private func quoteBlock(_ q: PostQuote) -> some View {
        let source = store.topics.first { $0.id == q.post }?.title ?? q.post
        return Button { openPost(q.post) } label: {
            VStack(alignment: .leading, spacing: 4) {
                Text(q.text).font(.subheadline).lineLimit(6)
                Text("Quoted from \(source)").font(.caption).foregroundStyle(Color.accentColor)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.leading, 10)
            .overlay(alignment: .leading) { Rectangle().fill(Color.accentColor).frame(width: 3) }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("thread.quote")
    }

    private var composer: some View {
        VStack(alignment: .leading, spacing: 8) {
            if let q = question?.q {
                Text(store.issueLinks.linked(AttributedString(q.question), context: store.issueContext(ref))).padding().frame(maxWidth: .infinity, alignment: .leading)
                    .glass(in: RoundedRectangle(cornerRadius: 20))
            }
            if shell.composing {
                ReplyBox(text: $text, images: $images, imageError: $imageError, cancel: { shell.composing = false }, send: send)
            } else {
                Button { shell.composing = true } label: {
                    Text("Reply").frame(maxWidth: .infinity).padding(.vertical, 12).contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .glass(in: Capsule())
            }
        }
        .padding(.horizontal)
        .padding(.bottom, 8)
    }

    private func send() {
        let body = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let attached = images
        guard !body.isEmpty || !attached.isEmpty else { return }
        clear()
        summaryChosen = false
        if let topic = store.leadTopic(ref), let worker = store.route(body, topic: topic) {
            let w = WorkerSend(text: body, seen: ownerRows(body))
            toWorkers.append(w)
            Task {
                if !(await store.sendToWorker(worker, text: body, images: attached)) {
                    toWorkers.removeAll { $0.id == w.id }
                    restore(body, attached)
                }
            }
            return
        }
        // An answer carries no images: with images attached the reply is a plain send and the question stays open.
        let open = attached.isEmpty ? question : nil
        if let open { shell.answered.insert(open.id) }
        Task {
            let sent = if let open {
                await store.answer(ref, question: open.q, text: body)
            } else {
                await store.send(ref, text: body, images: attached, topic: store.leadTopic(ref))
            }
            guard !sent else { return }
            if let open { shell.answered.remove(open.id) }
            restore(body, attached)
        }
    }

    private func clear() {
        text = ""
        images = []
        imageError = nil
        shell.composing = false
    }

    /// A send that failed goes back into the composer, unless the owner has typed since.
    private func restore(_ body: String, _ attached: [ImageAttachment]) {
        if text.isEmpty && images.isEmpty { (text, images) = (body, attached) }
        shell.composing = true
    }
}

/// A topic's summary lines, each opening the report it was made from, op's own fixed lines, and the hourglass.
private struct SummaryList: View {
    @Environment(AppModel.self) private var model
    let lines: [SummaryLine]
    let topic: String
    let busy: Bool
    @State private var open: Set<Int> = []

    var body: some View {
        ScrollViewReader { proxy in
            ScrollView {
                // Not lazy, as the Thread's messages.
                VStack(alignment: .leading, spacing: 14) {
                    ForEach(lines) { line in
                        if line.from == nil {
                            Text(verbatim: line.text).font(.subheadline.bold()).accessibilityIdentifier("summary.fixed")
                        } else {
                            report(line) {
                                open.formSymmetricDifference([line.n])
                                // The bottom anchor pushes the tapped line off screen as its report opens.
                                let anchor: UnitPoint? = open.contains(line.n) ? .top : nil
                                Task { proxy.scrollTo(line.n, anchor: anchor) }
                            }
                        }
                    }
                    if busy { Text("⏳").accessibilityLabel("Working").accessibilityIdentifier("summary.busy") }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding()
            }
            .defaultScrollAnchor(.bottom)
        }
    }

    @ViewBuilder private func report(_ line: SummaryLine, toggle: @escaping () -> Void) -> some View {
        let row = model.store.summaryRow(line, topic: topic), expanded = open.contains(line.n)
        let sender = model.store.threadSender(row ?? TopicLogLine(n: line.n, from: line.from), topic: topic)
        VStack(alignment: .leading, spacing: 6) {
            Button(action: toggle) {
                SenderRow(sender: sender) {
                    HStack(spacing: 6) {
                        SenderName(sender: sender)
                        Text("Summary").font(.caption).foregroundStyle(.secondary)
                    }
                } content: {
                    HStack {
                        Text(verbatim: line.text).multilineTextAlignment(.leading).frame(maxWidth: .infinity, alignment: .leading)
                        Image(systemName: expanded ? "chevron.up" : "chevron.down").imageScale(.small).foregroundStyle(.tertiary)
                    }
                }
                .frame(minHeight: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(row == nil)
            .accessibilityLabel("\(sender.label), Summary, \(line.text)")
            .accessibilityValue(expanded ? "Expanded" : "Collapsed")
            .accessibilityIdentifier("summary.line.\(line.n)")
            if expanded, let text = row?.text {
                NativeMarkdown(text: text).frame(maxWidth: .infinity, alignment: .leading).padding(.leading, 10)
                    .overlay(alignment: .leading) { Rectangle().fill(.tertiary).frame(width: 3) }
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("summary.full.\(line.n)")
            }
        }
        .id(line.n)
    }
}

/// A send to a worker from a lead's thread, shown in italics until the post holds more owner rows with its text than `seen`.
struct WorkerSend: Identifiable {
    let id = UUID()
    let text: String
    let seen: Int
}

/// The spinner and `Chief is working` while a post is made or its lead is in a turn.
struct WorkingIndicator: View {
    var body: some View {
        HStack(spacing: 8) {
            ProgressView()
            Text("Chief is working")
        }
        .font(.subheadline)
        .foregroundStyle(.secondary)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("thread.working")
    }
}

/// The open composer of a thread or a post: the pasted images, the text, Cancel and Send.
struct ReplyBox: View {
    @Binding var text: String
    @Binding var images: [ImageAttachment]
    @Binding var imageError: String?
    let cancel: () -> Void
    let send: () -> Void

    var body: some View {
        VStack(alignment: .trailing, spacing: 8) {
            if !images.isEmpty || imageError != nil {
                ImageAttachmentStrip(images: $images, error: imageError, scope: "reply")
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            PasteTextView(placeholder: "Reply", text: $text, images: $images, imageError: $imageError, identifier: "reply.text")
            HStack {
                Button("Cancel", action: cancel)
                Spacer()
                Button("Send", action: send).buttonStyle(.borderedProminent)
                    .disabled(text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && images.isEmpty)
            }
        }
        .padding()
        .glass(in: RoundedRectangle(cornerRadius: 24))
    }
}

/// Every entry of a session as the transcript holds it: messages, each tool with its first line, results, markers,
/// and the reply still being written. The rail's Back returns to the thread.
struct NativeInspector: View {
    @Environment(AppModel.self) private var model
    let ref: SessionRef
    @State private var loading = false

    private var store: MeshStore { model.store }

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 10) {
                Text("Inspector").font(.largeTitle.bold())
                if store.hasOlder(ref) {
                    Button(loading ? "Loading…" : "Load earlier") {
                        loading = true
                        Task {
                            await store.loadOlder(ref)
                            loading = false
                        }
                    }
                    .disabled(loading)
                    .accessibilityIdentifier("inspector.loadEarlier")
                }
                ForEach(store.transcripts[ref] ?? []) { e in
                    InspectorRow(e: e).frame(maxWidth: .infinity, alignment: .leading).accessibilityIdentifier("inspector.\(e.kind)")
                }
                if let tail = store.streaming[ref], !tail.isEmpty {
                    Text(tail).italic().foregroundStyle(.secondary).accessibilityIdentifier("inspector.streaming")
                }
            }
            .padding()
        }
        .defaultScrollAnchor(.bottom)
        .onAppear { store.opened(ref) }
        .onDisappear { store.closed(ref) }
        .task { await store.loadTranscript(ref) }
    }
}

/// One transcript entry as the Inspector draws it.
struct InspectorRow: View {
    let e: TranscriptEntry

    var body: some View {
        let text = e.text ?? ""
        switch e.kind {
        case "user", "assistant":
            VStack(alignment: .leading, spacing: 2) {
                Text(e.kind == "user" ? "User" : "Assistant").font(.caption.bold()).foregroundStyle(.secondary)
                NativeMarkdown(text: text).environment(\.issueLinks, .off)
            }
        case "tool":
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(e.tool ?? "Tool").font(.caption.monospaced().bold())
                Text(firstLine(text)).font(.caption.monospaced()).lineLimit(1).foregroundStyle(.secondary)
            }
        case "result":
            Text(text).font(.caption.monospaced()).lineLimit(6).foregroundStyle(.secondary)
                .padding(.leading, 12)
        case "marker":
            Text(text).font(.caption).foregroundStyle(.tertiary).frame(maxWidth: .infinity)
        default:
            Text("\(e.kind): \(firstLine(text))").font(.caption).foregroundStyle(.secondary)
        }
    }

    private func firstLine(_ s: String) -> String {
        s.split(separator: "\n").first.map(String.init) ?? ""
    }
}

/// One row of a lead's thread: a transcript entry, or a row of its post's log the lead never saw.
enum ThreadItem: Identifiable {
    case entry(TranscriptEntry)
    case part(TopicLogLine)

    var id: String {
        switch self {
        case .entry(let e): "e\(e.n)"
        case .part(let l): "p\(l.n)"
        }
    }
}

extension VerticalAlignment {
    private enum SenderLine: AlignmentID {
        static func defaultValue(in d: ViewDimensions) -> CGFloat { d[VerticalAlignment.center] }
    }
    /// The middle of a message header's first line, where its avatar is centred.
    fileprivate static let senderLine = VerticalAlignment(SenderLine.self)
}

private extension View {
    /// Marks the middle of this text's first line, also when the text wraps.
    func senderLine() -> some View {
        alignmentGuide(.senderLine) { ($0.height - $0[.lastTextBaseline] + $0[.firstTextBaseline]) / 2 }
    }

    /// A button label's 44 pt hit area; what it draws keeps its size.
    func hitArea() -> some View { frame(minWidth: 44, minHeight: 44, alignment: .leading).contentShape(Rectangle()) }
}

/// A sender's initial in a solid circle, the same in light and dark.
struct SenderAvatar: View {
    let sender: ThreadSender
    @ScaledMetric(relativeTo: .caption) private var scaled: CGFloat = 28

    private var fill: Color {
        let hex: UInt32
        switch sender.kind {
        case .chief: hex = 0x0B62C4
        case .owner, .notice, .terminal, .unknown: hex = 0x636366
        case .agent:
            let palette: [UInt32] = [0x7A4FD6, 0x1A7A48, 0xB0305F, 0x8A5A2B, 0x0F6E78]
            hex = palette[sender.label.lowercased().unicodeScalars.reduce(0) { $0 + Int($1.value) } % palette.count]
        }
        return Color(red: Double(hex >> 16 & 0xff) / 255, green: Double(hex >> 8 & 0xff) / 255, blue: Double(hex & 0xff) / 255)
    }

    var body: some View {
        let size = min(max(scaled, 28), 40)
        Text(sender.initial).font(.system(size: size * 0.46, weight: .semibold)).foregroundStyle(.white)
            .frame(width: size, height: size)
            .background(fill, in: Circle())
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(sender.label)
            .accessibilityIdentifier("thread.avatar.\(sender.initial)")
    }
}

/// A sender's name as a message header.
struct SenderName: View {
    let sender: ThreadSender

    var body: some View {
        Text(sender.label).font(.caption.bold()).foregroundStyle(sender.kind == .owner ? .secondary : .primary).senderLine()
    }
}

/// A message in a topic's window: the avatar beside the header and the content; at accessibility text sizes the content
/// takes the full width under them.
struct SenderRow<Header: View, Content: View>: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let sender: ThreadSender
    @ViewBuilder let header: Header
    @ViewBuilder let content: Content

    var body: some View {
        if typeSize.isAccessibilitySize {
            VStack(alignment: .leading, spacing: 6) {
                HStack(alignment: .senderLine, spacing: 10) {
                    SenderAvatar(sender: sender)
                    header
                }
                content
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        } else {
            HStack(alignment: .senderLine, spacing: 10) {
                SenderAvatar(sender: sender)
                VStack(alignment: .leading, spacing: 6) {
                    header
                    content
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
    }
}

/// The owner's message before the node's own copy of it arrives.
struct OwnerRow<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        SenderRow(sender: .owner) { SenderName(sender: .owner) } content: { content }
            .accessibilityElement(children: .contain)
            .accessibilityIdentifier("thread.entry")
    }
}

/// A participant's row: its avatar, its badge (the owner's is `you`), whom it went to, the text, and `[...]` with the work of its turn.
struct PartRow: View {
    @Environment(AppModel.self) private var model
    let line: TopicLogLine
    let topic: String
    let open: (SessionRef) -> Void
    @State private var work: [TranscriptEntry]?
    @State private var full = false

    var body: some View {
        let store = model.store
        let sender = store.threadSender(line, topic: topic)
        let from = sender.kind == .owner ? nil : line.fromSession ?? line.from
        let text = line.text ?? "", long = text.count > 500
        SenderRow(sender: sender) {
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 6) { names(sender, from) }
                VStack(alignment: .leading, spacing: 2) { names(sender, from) }
            }
        } content: {
            NativeMarkdown(text: long && !full ? String(text.prefix(500)) + "…" : text).frame(maxWidth: .infinity, alignment: .leading)
            if long {
                Button { full.toggle() } label: { Text(full ? "Show less" : "Show more").font(.caption).hitArea() }
                    .accessibilityIdentifier("part.full")
            }
            if line.entries != nil, from != nil {
                Button {
                    if work != nil { work = nil } else { Task { work = await store.turnEntries(line) } }
                } label: {
                    Text(work == nil ? "[...]" : "[–]").font(.caption.monospaced()).hitArea()
                }
                .accessibilityIdentifier("part.more")
                if let work {
                    VStack(alignment: .leading, spacing: 8) {
                        ForEach(work) { InspectorRow(e: $0).frame(maxWidth: .infinity, alignment: .leading) }
                    }
                    .padding(10)
                    .glass(in: RoundedRectangle(cornerRadius: 16))
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("part.work")
                }
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("thread.part")
    }

    /// The badge, or `you`, and whom the message went to.
    @ViewBuilder private func names(_ sender: ThreadSender, _ from: String?) -> some View {
        let store = model.store
        if let from {
            Button { open(store.participantRef(from)) } label: {
                Text(store.participantLabel(from)).font(.caption.bold()).padding(.horizontal, 8).padding(.vertical, 2)
                    .background(.quaternary, in: Capsule())
                    .hitArea()
            }
            .buttonStyle(.plain)
            .senderLine()
            .accessibilityIdentifier("part.badge")
        } else {
            SenderName(sender: sender)
        }
        if let to = line.toSession, to != "operator" {
            Text("→ \(store.participantLabel(to))").font(.caption).foregroundStyle(.secondary)
        }
    }
}

/// Which issue references the messages below a view link, and whose issues a bare `#N` names. Off unless a Thread or a post sets it.
struct IssueLinkScope: Equatable {
    static let off = IssueLinkScope(links: IssueLinks(), context: "")
    let links: IssueLinks
    let context: String?
}

extension EnvironmentValues {
    @Entry var issueLinks = IssueLinkScope.off
}

/// A message's Markdown, one view per block; text with no block draws as `nativeMarkdown`.
struct NativeMarkdown: View {
    @Environment(\.issueLinks) private var links
    @ScaledMetric private var indent = 20.0
    let text: String

    var body: some View {
        let blocks = MarkdownBlock.parse(text)
        if blocks.allSatisfy({ if case .text = $0 { true } else { false } }) {
            nativeMarkdown(text, links)
        } else {
            VStack(alignment: .leading, spacing: 0) {
                ForEach(Array(blocks.enumerated()), id: \.offset) { i, b in
                    block(b).padding(.top, i == 0 ? 0 : isItem(b) && isItem(blocks[i - 1]) ? 4 : 8)
                }
            }
        }
    }

    private func isItem(_ b: MarkdownBlock) -> Bool { if case .item = b { true } else { false } }

    @ViewBuilder private func block(_ b: MarkdownBlock) -> some View {
        switch b {
        case .text(let s): nativeMarkdown(s, links)
        case .details(let summary, let open, let body): NativeDetails(summary: summary, content: body, expanded: open)
        case .heading(let level, let s):
            nativeMarkdown(s, links).font(level == 1 ? .title2.bold() : level == 2 ? .title3.bold() : .headline)
        case .item(let depth, let marker, let s):
            HStack(alignment: .firstTextBaseline, spacing: 0) {
                Text(marker).foregroundStyle(.secondary).padding(.trailing, 4).frame(minWidth: indent, alignment: .leading)
                nativeMarkdown(s, links)
            }
            .padding(.leading, CGFloat(depth) * indent)
        case .code(let s): Text(verbatim: s).font(.footnote.monospaced())
        case .table(let align, let rows): NativeTable(align: align, rows: rows)
        case .quote(let s):
            NativeMarkdown(text: s).foregroundStyle(.secondary).padding(.leading, 10)
                .overlay(alignment: .leading) { Rectangle().fill(.tertiary).frame(width: 3) }
        case .rule: Divider()
        }
    }
}

/// A Markdown table; one wider than the message scrolls sideways.
private struct NativeTable: View {
    @Environment(\.issueLinks) private var links
    let align: [MarkdownBlock.Align]
    let rows: [[String]]

    var body: some View {
        ScrollView(.horizontal) {
            Grid(horizontalSpacing: 0, verticalSpacing: 0) {
                ForEach(Array(rows.enumerated()), id: \.offset) { r, row in
                    if r > 0 { Divider().gridCellUnsizedAxes(.horizontal) }
                    GridRow(alignment: .top) {
                        ForEach(Array(row.enumerated()), id: \.offset) { c, text in
                            cell(text, header: r == 0, align: c < align.count ? align[c] : .leading)
                        }
                    }
                }
            }
        }
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("markdown.table")
    }

    private func cell(_ text: String, header: Bool, align: MarkdownBlock.Align) -> some View {
        let column: HorizontalAlignment = align == .leading ? .leading : align == .center ? .center : .trailing
        let lines: TextAlignment = align == .leading ? .leading : align == .center ? .center : .trailing
        return CappedWidth {
            nativeMarkdown(text, links).font(.subheadline.weight(header ? .semibold : .regular).monospacedDigit()).multilineTextAlignment(lines)
        }
        .padding(.horizontal, 10).padding(.vertical, 6)
        .gridColumnAlignment(column)
    }
}

/// Its one view at its natural width up to 200 pt, then wrapped: a sideways scroll view proposes no width to wrap at.
private struct CappedWidth: Layout {
    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let width = min(subviews[0].sizeThatFits(.unspecified).width, 200)
        return subviews[0].sizeThatFits(ProposedViewSize(width: width, height: nil))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        subviews[0].place(at: bounds.origin, proposal: ProposedViewSize(bounds.size))
    }
}

private struct NativeDetails: View {
    let summary: String
    let content: String
    @State var expanded: Bool

    var body: some View {
        DisclosureGroup(isExpanded: $expanded) {
            NativeMarkdown(text: content).frame(maxWidth: .infinity, alignment: .leading)
        } label: {
            nativeMarkdown(summary)
        }
        .accessibilityIdentifier("markdown.details")
    }
}

/// Inline Markdown, whitespace kept, with the issue references of `scope` linked; the plain text when it does not parse.
func nativeMarkdown(_ text: String, _ scope: IssueLinkScope = .off) -> Text {
    let options = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
    let a = (try? AttributedString(markdown: text, options: options)) ?? AttributedString(text)
    return Text(scope.links.linked(a, context: scope.context))
}
#endif
