#if canImport(SwiftUI)
import AVFoundation
import Observation
import Speech
import SwiftUI
import OperatorActivity
import OperatorCore
#if os(iOS)
import MediaPlayer
#endif
#if os(iOS) && canImport(ActivityKit)
import ActivityKit
#endif

/// One line of the Voice Mode thread.
struct VoiceLine: Identifiable, Equatable {
    enum Kind: Equatable { case you, assistant, divider }
    let id = UUID()
    var kind: Kind
    var text = ""
    var uncertain = false
}

/// Voice Mode: the mic, the recognizer, the speaker and the page connection around one `VoiceTurn`. Held by `AppModel`, so a
/// conversation outlives its view and the lock.
@MainActor
@Observable
public final class VoiceModeController {
    public private(set) var active = false
    public private(set) var presence: VoicePresenceState = .idle
    public private(set) var level = 0.0
    private(set) var thread: [VoiceLine] = []
    private(set) var heard = ""
    private(set) var pending: Question?
    private(set) var held: String?
    private(set) var canSendHeld = false
    private(set) var notice: String?
    /// The session the pane menu's Voice chat chose; nil follows the assistant project.
    public private(set) var target: SessionRef?

    /// The page connector of the app's current source.
    @ObservationIgnored var connector: () -> FrameConnector? = { nil }
    @ObservationIgnored private var turn = VoiceTurn()
    @ObservationIgnored private var api: OperatorAPI?
    @ObservationIgnored private var ref: SessionRef?
    @ObservationIgnored private var run: Task<Void, Never>?
    @ObservationIgnored private var ticker: Task<Void, Never>?
    @ObservationIgnored private var listener: Listener?
    @ObservationIgnored private var speech = Speaker(appSession: true)
    @ObservationIgnored private let device = VoiceDevice()
    @ObservationIgnored private var speechID = 0
    @ObservationIgnored private var replyLine: UUID?
    @ObservationIgnored private var inFlightLine: UUID?
    @ObservationIgnored private var lastReply = ""
    @ObservationIgnored private var sentAny = false
    #if os(iOS)
    @ObservationIgnored private let bridge = AppleDeviceBridge()
    #endif

    public init() {}

    public func open(session: SessionRef? = nil) {
        guard !active else { return }
        active = true
        target = session
        turn = VoiceTurn()
        thread = []
        notice = nil
        replyLine = nil
        inFlightLine = nil
        lastReply = ""
        sentAny = false
        device.begin(toggle: { [weak self] in self?.apply(.toggle) }, control: { [weak self] in self?.control($0) })
        sync()
        run = Task { await self.follow() }
        ticker = Task {
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 100_000_000)
                self.apply(.tick(at: ProcessInfo.processInfo.systemUptime))
            }
        }
    }

    public func end() {
        guard active else { return }
        apply(.end)
    }

    public func apply(_ input: VoiceTurn.Input) {
        guard active else { return }
        show(input)
        let actions = turn.apply(input)
        sync()
        for a in actions { perform(a) }
    }

    func newTopic() {
        apply(.listen)
        perform(.newTopic)
    }

    /// The card's buttons.
    func confirm(_ yes: Bool) {
        guard let q = pending else { return }
        perform(.answer(id: q.id, text: yes ? VoiceTurn.confirmText : VoiceTurn.cancelText))
    }

    private func sync() {
        presence = turn.presence
        device.show(presence)
        heard = turn.heard
        pending = turn.pending
        held = turn.held
        canSendHeld = turn.canSendHeld
    }

    /// The thread shows the assistant's text as it grows.
    /// The session turns busy before the new user entry lands, so the previous answer arrives again; it is dropped until the reply text changes.
    private func show(_ input: VoiceTurn.Input) {
        guard case .reply(let text, _) = input else { return }
        let repeated = replyLine == nil && text == lastReply
        lastReply = text
        guard sentAny, !text.isEmpty, !repeated else { return }
        if let id = replyLine, let i = thread.firstIndex(where: { $0.id == id }) {
            thread[i].text = text
        } else {
            let line = VoiceLine(kind: .assistant, text: text)
            replyLine = line.id
            thread.append(line)
        }
    }

    private func perform(_ action: VoiceTurn.Action) {
        switch action {
        case .send(let text):
            let line = said(text)
            inFlightLine = line
            call(lineID: line) { api, ref in _ = try await api.send(ref, text: text, voice: true) }
        case .sendResults(let text):
            said(text)
            call { api, ref in _ = try await api.send(ref, text: text) }
        case .answer(let id, let text):
            let line = said(text)
            inFlightLine = line
            call(lineID: line) { api, ref in try await api.answer(ref, question: id, text: text) }
        case .newTopic:
            thread.append(VoiceLine(kind: .divider))
            replyLine = nil
            listener?.reset()
            call { api, ref in
                _ = try await api.client.call("slash", node: ref.node, params: .object(["name": .string(ref.name), "command": .string("/clear")]))
            }
        case .speak(let text):
            speechID += 1
            let id = speechID
            speech.speak(text) { [weak self] _ in
                guard let self, self.speechID == id else { return }
                self.apply(.spoken)
            }
        case .stopSpeaking:
            speechID += 1
            speech.stop()
        case .openMic:
            openMic()
        case .closeMic:
            listener?.stop()
            listener = nil
            level = 0
        case .earcon(let e):
            device.play(e)
        case .ended:
            finish()
        case .device(let requests):
            Task {
                var results: [DeviceResult] = []
                for r in requests { results.append(await self.runDevice(r)) }
                self.apply(.device(results))
            }
        }
    }

    private func runDevice(_ r: DeviceRequest) async -> DeviceResult {
        #if os(iOS)
        return await bridge.run(r)
        #else
        return DeviceResult(id: r.id, ok: false, error: "not available on this device")
        #endif
    }

    @discardableResult
    private func said(_ text: String) -> UUID {
        let line = VoiceLine(kind: .you, text: text)
        thread.append(line)
        replyLine = nil
        sentAny = true
        listener?.reset()
        return line.id
    }

    /// `lineID` is the `.you` line a send or answer carries: it is marked uncertain when the call fails.
    private func call(lineID: UUID? = nil, _ f: @escaping (OperatorAPI, SessionRef) async throws -> Void) {
        guard let api, let ref else {
            markUncertain(lineID)
            return apply(.failed)
        }
        Task {
            do {
                try await f(api, ref)
                if let lineID {
                    if self.inFlightLine == lineID { self.inFlightLine = nil }
                    self.apply(.delivered)
                }
            } catch {
                self.markUncertain(lineID)
                self.apply(.failed)
            }
        }
    }

    private func markUncertain(_ lineID: UUID?) {
        guard let lineID else { return }
        if inFlightLine == lineID { inFlightLine = nil }
        if let i = thread.firstIndex(where: { $0.id == lineID }) { thread[i].uncertain = true }
    }

    private func openMic() {
        if listener != nil { return }
        let l = Listener(
            text: { [weak self] in self?.apply(.heard($0, at: ProcessInfo.processInfo.systemUptime)) },
            level: { [weak self] in self?.level = $0 },
            failed: { [weak self] why in
                self?.notice = why
                self?.apply(.mute)
            })
        listener = l
        l.start()
    }

    private func finish() {
        run?.cancel()
        ticker?.cancel()
        run = nil
        ticker = nil
        speechID += 1
        speech.stop()
        listener?.stop()
        listener = nil
        device.end()
        let client = api?.client
        api = nil
        ref = nil
        target = nil
        Task { await client?.close() }
        level = 0
        active = false
        presence = .idle
    }

    /// A Live Activity button.
    private func control(_ name: String) {
        switch name {
        case "talk": apply(.listen)
        case "mute": apply(.mute)
        case "end": end()
        default: break
        }
    }

    /// Connects, finds the session, and follows it; on a lost connection the presence sleeps and it tries again.
    private func follow() async {
        var first = true
        while !Task.isCancelled {
            var client: PageClient?
            do {
                guard let connector = connector() else { throw ClientError.notConnected }
                let c = PageClient(connection: try await connector.connect())
                client = c
                await c.start()
                let api = OperatorAPI(client: c)
                let override = UserDefaults.standard.string(forKey: Prefs.voiceProjectKey)
                let session = VoiceSession(api: api, override: override)
                let ref: SessionRef
                if let target {
                    ref = target
                } else {
                    ref = try await session.resolve()
                    if ref == VoiceSession.chief { target = ref }
                }
                self.api = api
                self.ref = ref
                var live = false
                for try await input in await session.follow(ref) {
                    if !live {
                        // Live only once a read succeeds, so a read that keeps failing does not sound the tones at each retry.
                        live = true
                        notice = nil
                        let hadHeld = held != nil
                        apply(.connection(live: true, session: ref))
                        if hadHeld, held == nil { listener?.reset() }
                        if first { apply(.listen) }
                        first = false
                    }
                    apply(input)
                }
            } catch {
                if Task.isCancelled { break }
                notice = "Voice Mode is not connected: \(error.localizedDescription)"
            }
            await client?.close()
            api = nil
            markUncertain(inFlightLine)
            apply(.connection(live: false))
            try? await Task.sleep(nanoseconds: 2_000_000_000)
        }
    }
}

// MARK: the device around the loop

/// The audio session, the AirPods and Lock Screen controls, the earcons and the Live Activity: everything Voice Mode holds on the
/// device while it is open, so it keeps working with the screen off.
@MainActor
private final class VoiceDevice {
    private let earcons = Earcons()
    #if os(iOS)
    private var remote: [(MPRemoteCommand, Any)] = []
    #endif
    #if os(iOS) && canImport(ActivityKit)
    private var control: NSObjectProtocol?
    private var activity: Activity<VoiceActivityAttributes>?
    private var shown = ""
    #endif

    func begin(toggle: @escaping () -> Void, control: @escaping (String) -> Void) {
        #if os(iOS)
        let session = AVAudioSession.sharedInstance()
        try? session.setCategory(.playAndRecord, mode: .voiceChat, options: [.defaultToSpeaker, .allowBluetoothHFP, .allowBluetoothA2DP])
        try? session.setActive(true)
        let center = MPRemoteCommandCenter.shared()
        for command in [center.playCommand, center.pauseCommand, center.togglePlayPauseCommand] {
            command.isEnabled = true
            let token = command.addTarget { _ in
                Task { @MainActor in toggle() }
                return .success
            }
            remote.append((command, token))
        }
        // Play and pause reach the app that last played audio, so Voice Mode presents itself as playing.
        MPNowPlayingInfoCenter.default().nowPlayingInfo = [MPMediaItemPropertyTitle: "Voice Mode"]
        MPNowPlayingInfoCenter.default().playbackState = .playing
        #endif
        #if os(iOS) && canImport(ActivityKit)
        self.control = NotificationCenter.default.addObserver(forName: .opVoiceControl, object: nil, queue: .main) { note in
            let name = note.userInfo?["control"] as? String ?? ""
            Task { @MainActor in control(name) }
        }
        guard ActivityAuthorizationInfo().areActivitiesEnabled else { return }
        for a in Activity<VoiceActivityAttributes>.activities { Task { await a.end(nil, dismissalPolicy: .immediate) } }
        shown = Self.label(.idle)
        activity = try? Activity.request(attributes: VoiceActivityAttributes(),
                                         content: ActivityContent(state: .init(label: shown), staleDate: nil))
        #endif
    }

    func show(_ presence: VoicePresenceState) {
        #if os(iOS) && canImport(ActivityKit)
        let label = Self.label(presence)
        guard let activity, label != shown else { return }
        shown = label
        Task { await activity.update(ActivityContent(state: .init(label: label), staleDate: nil)) }
        #endif
    }

    func play(_ e: VoiceTurn.Earcon) { earcons.play(e) }

    func end() {
        earcons.stop()
        #if os(iOS)
        for (command, token) in remote {
            command.removeTarget(token)
            command.isEnabled = false
        }
        remote = []
        MPNowPlayingInfoCenter.default().nowPlayingInfo = nil
        MPNowPlayingInfoCenter.default().playbackState = .stopped
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        #endif
        #if os(iOS) && canImport(ActivityKit)
        if let control { NotificationCenter.default.removeObserver(control) }
        control = nil
        for a in Activity<VoiceActivityAttributes>.activities { Task { await a.end(nil, dismissalPolicy: .immediate) } }
        activity = nil
        #endif
    }

    static func label(_ p: VoicePresenceState) -> String {
        switch p {
        case .idle: return "Ready"
        case .listening: return "Listening"
        case .thinking, .tools, .delegating: return "Thinking"
        case .speaking: return "Speaking"
        case .confirm: return "Confirming"
        case .asleep: return "Reconnecting"
        }
    }
}

/// Short synthesized tones, under 300 ms each, one pattern per earcon.
@MainActor
private final class Earcons {
    private let engine = AVAudioEngine()
    private let player = AVAudioPlayerNode()
    private let format = AVAudioFormat(standardFormatWithSampleRate: 44100, channels: 1)!
    private var attached = false

    func play(_ e: VoiceTurn.Earcon) {
        if !attached {
            engine.attach(player)
            engine.connect(player, to: engine.mainMixerNode, format: format)
            attached = true
        }
        if !engine.isRunning { try? engine.start() }
        guard engine.isRunning, let buffer = tones(e) else { return }
        player.scheduleBuffer(buffer, at: nil)
        player.play()
    }

    func stop() {
        guard attached else { return }
        player.stop()
        engine.stop()
    }

    /// Notes of (hertz, milliseconds): listen rises once, send is a quick up-step, working one quiet low note, reconnect a soft pair, error a low drop.
    private func tones(_ e: VoiceTurn.Earcon) -> AVAudioPCMBuffer? {
        let notes: [(Double, Double)]
        switch e {
        case .listen: notes = [(880, 90)]
        case .send: notes = [(660, 60), (990, 90)]
        case .working: notes = [(330, 160)]
        case .reconnect: notes = [(523, 80), (784, 110)]
        case .error: notes = [(262, 110), (196, 150)]
        }
        let volume = e == .working ? 0.06 : 0.25
        let rate = format.sampleRate
        var samples: [Float] = []
        for (hz, ms) in notes {
            let n = Int(rate * ms / 1000)
            for i in 0..<n {
                let t = Double(i) / rate
                let attack = min(1, t / 0.005)
                let decay = exp(-4 * Double(i) / Double(n))
                samples.append(Float(volume * attack * decay * sin(2 * .pi * hz * t)))
            }
        }
        guard let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(samples.count)),
              let out = buffer.floatChannelData?[0] else { return nil }
        buffer.frameLength = AVAudioFrameCount(samples.count)
        for (i, s) in samples.enumerated() { out[i] = s }
        return buffer
    }
}

// MARK: speech out

#if os(iOS)
private typealias Speaker = AppleTTSProvider
#else
@MainActor
private final class Speaker: NSObject, AVSpeechSynthesizerDelegate {
    private let synth = AVSpeechSynthesizer()
    private var done: ((String?) -> Void)?
    private var current: AVSpeechUtterance?

    init(appSession: Bool) {
        super.init()
        synth.delegate = self
    }

    func speak(_ text: String, done: @escaping (String?) -> Void) {
        stop()
        self.done = done
        let u = AVSpeechUtterance(string: text)
        current = u
        synth.speak(u)
    }

    func stop() {
        current = nil
        synth.stopSpeaking(at: .immediate)
        finished()
    }

    nonisolated func speechSynthesizer(_ s: AVSpeechSynthesizer, didFinish u: AVSpeechUtterance) { Task { @MainActor in self.ended(u) } }
    nonisolated func speechSynthesizer(_ s: AVSpeechSynthesizer, didCancel u: AVSpeechUtterance) { Task { @MainActor in self.ended(u) } }

    private func ended(_ u: AVSpeechUtterance) {
        if current === u { current = nil; finished() }
    }

    private func finished() {
        let d = done
        done = nil
        d?(nil)
    }
}
#endif

// MARK: speech in

/// The live request the audio tap feeds; swapped when a recognizer task is recycled.
private final class RequestBox: @unchecked Sendable {
    private let lock = NSLock()
    private var request: SFSpeechAudioBufferRecognitionRequest?

    func set(_ r: SFSpeechAudioBufferRecognitionRequest?) {
        lock.lock()
        request = r
        lock.unlock()
    }

    func append(_ b: AVAudioPCMBuffer) {
        lock.lock()
        let r = request
        lock.unlock()
        r?.append(b)
    }
}

extension AVAudioInputNode {
    /// The format to tap. Throws when there is no input to hear (0 Hz or no channel): a tap would raise an exception that quits the app.
    func tapFormat() throws -> AVAudioFormat {
        let format = outputFormat(forBus: 0)
        guard format.sampleRate > 0, format.channelCount > 0 else { throw CocoaError(.featureUnsupported) }
        return format
    }
}

/// The mic and an on-device recognizer: the iOS 26 speech model when the device has it, else the older recognizer. Each of the
/// older one's tasks lives at most `taskSeconds`; the next one is already fed before the old one is ended,
/// and every task keeps its own `DictationText`, so the turn's text is their texts in order and no word is lost.
@MainActor
private final class Listener {
    static let taskSeconds: UInt64 = 50

    private let engine = AVAudioEngine()
    private let box = RequestBox()
    private let onText: (String) -> Void
    private let onLevel: (Double) -> Void
    private let onFailed: (String) -> Void
    private var recognizer: SFSpeechRecognizer?
    private var gen = 0
    private var floor = 0
    private var texts: [Int: DictationText] = [:]
    private var tasks: [Int: SFSpeechRecognitionTask] = [:]
    private var timer: Task<Void, Never>?
    private var running = false
    private var quickErrors = 0
    private var cancelLive: (() -> Void)?

    init(text: @escaping (String) -> Void, level: @escaping (Double) -> Void, failed: @escaping (String) -> Void) {
        onText = text
        onLevel = level
        onFailed = failed
    }

    func start() {
        SFSpeechRecognizer.requestAuthorization { status in
            Task { @MainActor in
                guard status == .authorized else { return self.onFailed("Allow Speech Recognition in Settings › Privacy to use Voice Mode.") }
                #if os(iOS) && compiler(>=6.2)
                if #available(iOS 26, *) { return self.beginLive() }
                #endif
                self.begin()
            }
        }
    }

    func stop() {
        running = false
        gen += 1
        cancelLive?()
        timer?.cancel()
        for t in tasks.values { t.cancel() }
        tasks = [:]
        box.set(nil)
        if engine.isRunning { engine.stop() }
        engine.inputNode.removeTap(onBus: 0)
    }

    /// A new turn: what was heard so far is dropped.
    func reset() {
        floor = gen + 1
        texts = [:]
        #if os(iOS) && compiler(>=6.2)
        if #available(iOS 26, *), let cancelLive {
            cancelLive()
            return beginLive()
        }
        #endif
        guard running else { return }
        for t in tasks.values { t.cancel() }
        tasks = [:]
        task()
    }

    private static let unavailable = "On-device speech recognition is not available. Check Speech Recognition and Microphone in Settings › Privacy."

    #if os(iOS) && compiler(>=6.2)
    /// One turn through the iOS 26 speech model; `reset` starts another, so the old turn's late words never arrive.
    @available(iOS 26, *)
    private func beginLive() {
        gen += 1
        let mine = gen
        Task {
            let live = await AnalyzerTranscription.make(locale: .current, fast: true)
            guard self.gen == mine else { return }
            guard let live else { return self.begin() }
            self.cancelLive = { live.cancel() }
            let level = self.onLevel
            var text = DictationText()
            do {
                // It can only change while the engine is stopped, and a later turn starts with it running.
                let input = self.engine.inputNode
                if !input.isVoiceProcessingEnabled { try input.setVoiceProcessingEnabled(true) }
                try await live.start(engine: self.engine, audio: { buffer in
                    let rms = Self.rms(buffer)
                    Task { @MainActor in level(rms) }
                }, heard: { s, final in
                    text.hear(s, final: final)
                    self.onText(text.text)
                }, ended: { why in self.onFailed(why ?? Self.unavailable) })
            } catch {
                if self.gen == mine { self.onFailed(Self.unavailable) }
            }
        }
    }
    #endif

    private func begin() {
        guard let r = SFSpeechRecognizer(locale: .current), r.isAvailable, r.supportsOnDeviceRecognition else { return onFailed(Self.unavailable) }
        recognizer = r
        do {
            // Echo cancellation lets the mic stay open while the reply is spoken, for barge-in.
            try engine.inputNode.setVoiceProcessingEnabled(true)
            let input = engine.inputNode
            let box = self.box
            let level = onLevel
            input.installTap(onBus: 0, bufferSize: 1024, format: try input.tapFormat()) { buffer, _ in
                box.append(buffer)
                let rms = Self.rms(buffer)
                Task { @MainActor in level(rms) }
            }
            engine.prepare()
            try engine.start()
            running = true
            task()
        } catch {
            onFailed(Self.unavailable)
        }
    }

    /// Starts a recognizer task on a new request; the tap feeds it from now on. The old task is ended, not cancelled, so its
    /// last words still arrive.
    private func task() {
        guard let recognizer else { return }
        gen += 1
        let mine = gen
        let request = SFSpeechAudioBufferRecognitionRequest()
        request.requiresOnDeviceRecognition = true
        request.shouldReportPartialResults = true
        request.addsPunctuation = true
        box.set(request)
        let started = ProcessInfo.processInfo.systemUptime
        tasks[mine] = recognizer.recognitionTask(with: request) { [weak self] result, error in
            let text = result?.bestTranscription.formattedString
            let at = result?.bestTranscription.segments.first?.timestamp
            let final = result?.isFinal ?? false
            let failed = error != nil
            Task { @MainActor in self?.took(mine, text, at, final: final, failed: failed, started: started, request) }
        }
        timer?.cancel()
        timer = Task {
            try? await Task.sleep(nanoseconds: Self.taskSeconds * 1_000_000_000)
            guard !Task.isCancelled, self.running, self.gen == mine else { return }
            let old = request
            self.task()
            old.endAudio()
        }
    }

    private func took(_ id: Int, _ text: String?, _ start: Double?, final: Bool, failed: Bool, started: TimeInterval,
                      _ request: SFSpeechAudioBufferRecognitionRequest) {
        guard running, id >= floor else { return }
        if let text {
            texts[id, default: DictationText()].update(text, start: start)
            onText(texts.keys.sorted().compactMap { texts[$0]?.text }.filter { !$0.isEmpty }.joined(separator: " "))
        }
        guard id == gen, final || failed else { return }
        // The current task ended on its own (a pause, or an error): the next one carries on.
        texts[id]?.commit()
        quickErrors = failed && ProcessInfo.processInfo.systemUptime - started < 1 ? quickErrors + 1 : 0
        guard quickErrors < 4 else {
            running = false
            return onFailed("Speech recognition keeps failing. Try again in a moment.")
        }
        task()
    }

    nonisolated private static func rms(_ b: AVAudioPCMBuffer) -> Double {
        guard let ch = b.floatChannelData?[0], b.frameLength > 0 else { return 0 }
        var sum: Float = 0
        for i in 0..<Int(b.frameLength) { sum += ch[i] * ch[i] }
        return min(1, Double((sum / Float(b.frameLength)).squareRoot()) * 6)
    }
}

// MARK: view

/// The Voice Mode screen: the thread, Pip, the question card and the controls, in a rail on the right on iOS.
struct VoiceModeView: View {
    @Environment(AppModel.self) private var model
    @AppStorage("voice.presence") private var styleName = VoicePresenceStyle.pip.rawValue
    #if os(iOS)
    @State private var insets = EdgeInsets()
    #endif

    private var voice: VoiceModeController { model.voice }

    var body: some View {
        #if os(iOS)
        let layout = RailLayout(insets: insets)
        content
            .padding(.trailing, layout.reserve)
            .overlay { rail.railPlacement(layout) }
            .onGeometryChange(for: EdgeInsets.self) { $0.safeAreaInsets } action: { insets = $0 }
            .background(Color.black.opacity(0.92).ignoresSafeArea())
            .preferredColorScheme(.dark)
        #else
        VStack(spacing: 12) {
            content
            controls
        }
        .padding()
        .background(Color.black.opacity(0.92).ignoresSafeArea())
        .preferredColorScheme(.dark)
        .frame(minWidth: 420, minHeight: 560)
        #endif
    }

    private var content: some View {
        VStack(spacing: 12) {
            if let target = voice.target { Text(target.name).font(.headline) }
            thread
            if let notice = voice.notice {
                Text(notice).font(.callout).foregroundStyle(.secondary).multilineTextAlignment(.center)
            }
            if let q = voice.pending { card(q) }
            if let held = voice.held {
                heldCard(held)
            } else if !voice.heard.isEmpty {
                Text(voice.heard).font(.callout).foregroundStyle(.secondary).lineLimit(2)
            }
            PresenceView(state: voice.presence, level: voice.level, style: VoicePresenceStyle(rawValue: styleName) ?? .pip)
                .frame(maxHeight: 190)
                .contentShape(Rectangle())
                .onTapGesture { voice.apply(.toggle) }
        }
        .padding()
    }

    private var thread: some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 10) {
                    ForEach(voice.thread) { line in
                        switch line.kind {
                        case .divider:
                            HStack { Divider(); Text("New topic").font(.caption).foregroundStyle(.secondary); Divider() }
                        case .you:
                            VStack(alignment: .trailing, spacing: 2) {
                                Text(line.text).foregroundStyle(.secondary)
                                if line.uncertain { Text("Delivery uncertain").font(.caption).foregroundStyle(.orange) }
                            }
                            .frame(maxWidth: .infinity, alignment: .trailing)
                        case .assistant:
                            Text(line.text).frame(maxWidth: .infinity, alignment: .leading)
                        }
                    }
                    Color.clear.frame(height: 1).id("end")
                }
            }
            .onChange(of: voice.thread) { proxy.scrollTo("end") }
        }
    }

    private func card(_ q: Question) -> some View {
        VStack(spacing: 10) {
            Text(q.question).font(.headline).multilineTextAlignment(.center)
            HStack {
                Button("Cancel") { voice.confirm(false) }.buttonStyle(.bordered)
                Button("Confirm") { voice.confirm(true) }.buttonStyle(.borderedProminent)
            }
        }
        .padding()
        .frame(maxWidth: .infinity)
        .background(.thinMaterial, in: RoundedRectangle(cornerRadius: 14))
    }

    /// The transcript held across a dropped connection; Send shows once the same session is back.
    private func heldCard(_ text: String) -> some View {
        VStack(spacing: 10) {
            Text(text).font(.callout).multilineTextAlignment(.center).lineLimit(4)
            if voice.canSendHeld {
                Button("Send") { voice.apply(.sendHeld) }.buttonStyle(.borderedProminent)
            }
        }
        .padding()
        .frame(maxWidth: .infinity)
        .background(.thinMaterial, in: RoundedRectangle(cornerRadius: 14))
    }

    #if os(iOS)
    private var rail: some View {
        VStack(spacing: 4) {
            railButton("Talk", "mic.fill") { voice.apply(.listen) }
            railButton("Mute", "mic.slash.fill") { voice.apply(.mute) }
            railButton("New", "arrow.counterclockwise") { voice.newTopic() }
            railButton("End", "xmark.circle.fill") { voice.end() }
        }
        .padding(.vertical, 6)
        .padding(.horizontal, RailLayout(insets: insets).side)
        .glass(in: Capsule())
    }
    #else
    private var controls: some View {
        HStack(spacing: 10) {
            Button("Talk", systemImage: "mic.fill") { voice.apply(.listen) }
            Button("Mute", systemImage: "mic.slash.fill") { voice.apply(.mute) }
            Button("New", systemImage: "arrow.counterclockwise") { voice.newTopic() }
            Button("End", systemImage: "xmark.circle.fill", role: .destructive) { voice.end() }
        }
        .buttonStyle(.bordered)
        .labelStyle(.titleAndIcon)
        .lineLimit(1)
    }
    #endif
}
#endif
