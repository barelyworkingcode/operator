#if os(iOS) && canImport(SwiftUI)
import SwiftUI
import OperatorCore

/// Pulse's `+`: one text box. Send closes the sheet and hands the post to the shell, which makes it with a lead
/// (`topic.new`), whose first line is its title. A quote shows above the box; ✕ drops it and keeps the text.
struct NativeCompose: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let post: (PostDraft) -> Void
    @State private var quote: PostQuote?
    @State private var text = ""
    @State private var images: [ImageAttachment] = []
    @State private var imageError: String?

    init(quote: PostQuote? = nil, post: @escaping (PostDraft) -> Void) {
        _quote = State(initialValue: quote)
        self.post = post
    }

    private var empty: Bool { text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && images.isEmpty }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Button("Cancel") { dismiss() }
                Spacer()
                Text("New post").font(.headline)
                Spacer()
                Button("Send", action: send).buttonStyle(.borderedProminent).disabled(empty)
            }
            if let q = quote { preview(q) }
            if !images.isEmpty || imageError != nil { ImageAttachmentStrip(images: $images, error: imageError, scope: "compose") }
            PasteTextView(placeholder: "What is on your mind?", text: $text, images: $images, imageError: $imageError,
                          identifier: "compose.text", lines: 4...12)
            Spacer()
        }
        .padding()
        .presentationDetents([.medium, .large])
        .sheetMaterial()
    }

    private func send() {
        post(PostDraft(text: text, images: images, quote: quote))
        dismiss()
    }

    private func preview(_ q: PostQuote) -> some View {
        let source = model.store.topics.first { $0.id == q.post }?.title ?? q.post
        return HStack(alignment: .top, spacing: 8) {
            VStack(alignment: .leading, spacing: 2) {
                Text("Quoting \(source)").font(.caption).foregroundStyle(.secondary)
                Text(q.text).font(.subheadline).lineLimit(4)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            Button { quote = nil } label: { Image(systemName: "xmark").frame(width: 32, height: 32) }
                .buttonStyle(.plain)
                .accessibilityLabel("Remove quote")
                .accessibilityIdentifier("compose.unquote")
        }
        .padding(.leading, 10)
        .overlay(alignment: .leading) { Rectangle().fill(Color.accentColor).frame(width: 3) }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("compose.quote")
    }
}

/// A new post while `topic.new` runs: its text in italics and the working line, or the refusal under the text.
struct NativePosting: View {
    let id: UUID
    let shell: ShellState

    var body: some View {
        let draft = shell.posts[id]
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                Text(draft?.text ?? "").italic().foregroundStyle(.secondary).textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .accessibilityIdentifier("posting.text")
                if let failure = draft?.failure {
                    Text(failure).font(.footnote).foregroundStyle(.red).accessibilityIdentifier("posting.failure")
                } else {
                    WorkingIndicator()
                }
            }
            .padding()
        }
    }
}

/// A message one paragraph per view. A long-press quotes the paragraph, or the whole message, of post `post` into a new
/// post; a passage no loaded row of the post holds gets no Quote. With no `post`, any passage quotes, naming no row.
struct QuotableText: View {
    @Environment(AppModel.self) private var model
    let post: String?
    let text: String
    let quote: (PostQuote) -> Void

    private func passage(_ t: String) -> PostQuote? {
        guard let post else { return PostQuote(post: "", n: 0, text: t) }
        return model.store.quote(post: post, text: t)
    }

    var body: some View {
        let whole = passage(text)
        VStack(alignment: .leading, spacing: 10) {
            ForEach(Array(MeshStore.paragraphs(text).enumerated()), id: \.offset) { _, p in paragraph(p, whole: whole) }
        }
    }

    private func paragraph(_ p: String, whole: PostQuote?) -> some View {
        let one = passage(p)
        return NativeMarkdown(text: p).frame(maxWidth: .infinity, alignment: .leading)
            .contextMenu {
                if let one { Button("Quote") { quote(one) }.accessibilityIdentifier("post.quote") }
                if let whole { Button("Quote whole post") { quote(whole) }.accessibilityIdentifier("post.quoteall") }
            }
    }
}

/// A post with no lead yet (`op topic new --post`): its text and a Reply box. A reply starts the lead with the post,
/// then the thread replaces this view.
struct NativePostView: View {
    @Environment(AppModel.self) private var model
    let id: String
    let shell: ShellState
    let opened: (SessionRef) -> Void
    let quote: (PostQuote) -> Void
    @State private var text = ""
    /// The reply sent, shown in italics until the lead's thread replaces this view.
    @State private var sent: String?
    @State private var failure: String?
    @State private var images: [ImageAttachment] = []
    @State private var imageError: String?

    private var store: MeshStore { model.store }
    private var topic: TopicRecord? { store.topics.first { $0.id == id } }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                Text(topic?.title ?? id).font(.title2.bold())
                if let sender = store.postSender(id) {
                    SenderRow(sender: sender) { SenderName(sender: sender) } content: {
                        QuotableText(post: id, text: store.postText(id) ?? "", quote: quote)
                    }
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("thread.entry")
                    .environment(\.issueLinks, IssueLinkScope(links: store.issueLinks, context: store.issueContext(topic: id)))
                }
                if let sent {
                    OwnerRow { Text(sent).italic().foregroundStyle(.secondary) }
                    WorkingIndicator()
                }
                if let failure { Text(failure).font(.footnote).foregroundStyle(.red) }
            }
            .padding()
        }
        .safeAreaInset(edge: .bottom) { composer }
        .onDisappear { shell.composing = false }
        .task { await store.loadTopicLogs() }
    }

    private var composer: some View {
        Group {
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
        failure = nil
        sent = body
        text = ""
        images = []
        imageError = nil
        shell.composing = false
        Task {
            guard let lead = await store.replyToPost(id, text: body, images: attached) else {
                failure = store.lastError ?? "The reply was not sent."
                sent = nil
                if text.isEmpty && images.isEmpty { (text, images) = (body, attached) }
                shell.composing = true
                return
            }
            opened(lead)
        }
    }
}

/// Every post's messages, the newest first: when, which post, who, and the first line. A row opens its post.
struct NativeActivity: View {
    @Environment(AppModel.self) private var model
    let open: (TopicRecord) -> Void

    var body: some View {
        let rows = model.store.activity()
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 12) {
                Text("Activity").font(.largeTitle.bold())
                if rows.isEmpty { EmptyState(art: .cards, title: "No activity yet", message: "Messages on your posts show up here.") }
                ForEach(rows) { r in
                    Button { open(r.topic) } label: { row(r) }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("activity.\(r.id)")
                }
            }
            .padding()
        }
        .task { await model.store.loadTopicLogs() }
    }

    private func row(_ r: PostActivity) -> some View {
        let first = (r.line.text ?? "").split(separator: "\n").map { $0.trimmingCharacters(in: .whitespaces) }.first { !$0.isEmpty } ?? ""
        return VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 6) {
                Text(r.topic.title).font(.caption.bold())
                Text(r.author).font(.caption).foregroundStyle(.secondary)
                Spacer()
                TimelineView(.everyMinute) { ctx in
                    Text(NativePulse.compactAgo(r.at, now: ctx.date)).font(.caption).foregroundStyle(.tertiary)
                }
            }
            Text(NativePulse.plainPreview(first)).font(.subheadline).lineLimit(2)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .contentShape(Rectangle())
    }
}
#endif
