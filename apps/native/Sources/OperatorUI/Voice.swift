#if os(iOS)
import AVFoundation
import Speech
import OperatorCore

/// The iOS app's on-device voice for the page: dictation, and read-aloud through a `TTSProvider`. One dictation and one reading at a
/// time; callbacks from a task or utterance that has ended are dropped. Events go to the page through `send` (event name, detail).
@MainActor
final class VoiceController {
    private static let unavailable = "On-device dictation is not available. Check Speech Recognition and Microphone in Settings › Privacy."

    private final class Dictation {
        let engine = AVAudioEngine()
        var request = SFSpeechAudioBufferRecognitionRequest()
        var task: SFSpeechRecognitionTask?
        var text = DictationText()
        var finishLive: (() -> Void)?
        var cancelLive: (() -> Void)?
    }

    private let send: (String, [String: Any]) -> Void
    private let tts: any TTSProvider
    private var dictation: Dictation?
    private var utterance = 0
    private var speaking = false

    init(tts: (any TTSProvider)? = nil, send: @escaping (String, [String: Any]) -> Void) {
        self.tts = tts ?? AppleTTSProvider()
        self.send = send
        NotificationCenter.default.addObserver(forName: AVAudioSession.interruptionNotification, object: nil, queue: .main) { [weak self] note in
            guard let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt,
                  AVAudioSession.InterruptionType(rawValue: raw) == .began else { return }
            MainActor.assumeIsolated { self?.interrupted() }
        }
    }

    func handle(_ command: VoiceCommand) {
        switch command {
        case .sttStart: start()
        case .sttStop: stopListening()
        case .sttCancel: end(dictation)
        case .ttsSpeak(let text): stopListening(); speak(text)
        case .ttsStop: stopSpeaking()
        }
    }

    /// Ends dictation without telling the page: the page is gone or going.
    func stopAll() {
        end(dictation)
        utterance += 1; speaking = false
        tts.stop()
    }

    private func speak(_ text: String) {
        utterance += 1
        let mine = utterance
        speaking = true
        tts.speak(text) { [weak self] why in
            guard let self, self.utterance == mine else { return }
            self.speaking = false
            self.send("op-host-tts", why.map { ["state": "error", "error": $0] } ?? ["state": "idle"])
        }
    }

    /// Stops the reading and tells the page, once.
    private func stopSpeaking() {
        guard speaking else { return }
        utterance += 1; speaking = false
        tts.stop()
        send("op-host-tts", ["state": "idle"])
    }

    private func start() {
        stopSpeaking()
        end(dictation)
        let d = Dictation()
        dictation = d
        SFSpeechRecognizer.requestAuthorization { status in
            Task { @MainActor [weak self] in
                guard let self, self.dictation === d else { return }
                if status == .authorized { self.begin(d) } else { self.fail(d, Self.unavailable) }
            }
        }
    }

    /// Uses the iOS 26 speech model when the device has it for the locale, else the older recognizer.
    private func begin(_ d: Dictation) {
        #if compiler(>=6.2)
        if #available(iOS 26, *) {
            Task { [weak self] in
                let live = await AnalyzerTranscription.make(locale: .current)
                guard let self, self.dictation === d else { return }
                if let live { self.beginLive(d, live) } else { self.beginRecognizer(d) }
            }
            return
        }
        #endif
        beginRecognizer(d)
    }

    private static func activateSession(_ engine: AVAudioEngine) throws {
        let session = AVAudioSession.sharedInstance()
        try session.setCategory(.playAndRecord, mode: .voiceChat, options: [.defaultToSpeaker, .allowBluetoothHFP])
        try session.setActive(true)
        try engine.inputNode.setVoiceProcessingEnabled(true)
    }

    private func beginRecognizer(_ d: Dictation) {
        guard let recognizer = SFSpeechRecognizer(locale: .current), recognizer.isAvailable, recognizer.supportsOnDeviceRecognition else {
            return fail(d, Self.unavailable)
        }
        do {
            try Self.activateSession(d.engine)
            try listen(d, recognizer)
            d.engine.prepare()
            try d.engine.start()
        } catch {
            return fail(d, Self.unavailable)
        }
    }

    /// Feeds the microphone to a new request and task. A task that ends while the engine still runs (a long pause, or the
    /// recognizer's time limit) is replaced by another, and the text carries on.
    private func listen(_ d: Dictation, _ recognizer: SFSpeechRecognizer) throws {
        let format = try d.engine.inputNode.tapFormat()
        let request = SFSpeechAudioBufferRecognitionRequest()
        request.requiresOnDeviceRecognition = true
        request.shouldReportPartialResults = true
        request.addsPunctuation = true
        d.request = request
        let input = d.engine.inputNode
        input.removeTap(onBus: 0)
        input.installTap(onBus: 0, bufferSize: 1024, format: format) { buffer, _ in request.append(buffer) }
        d.task = recognizer.recognitionTask(with: request) { [weak self] result, error in
            let text = result?.bestTranscription.formattedString
            let start = result?.bestTranscription.segments.first?.timestamp
            let isFinal = result?.isFinal ?? false
            let why = error?.localizedDescription
            Task { @MainActor [weak self] in
                guard let self, self.dictation === d, d.request === request else { return }
                if let text { d.text.update(text, start: start) }
                if isFinal, d.engine.isRunning {
                    d.text.commit()
                    do { try self.listen(d, recognizer) } catch { return self.fail(d, Self.unavailable) }
                    self.send("op-host-stt", ["state": "recording", "text": d.text.text])
                } else if isFinal {
                    self.finish(error: nil)
                } else if let why {
                    self.finish(error: why)
                } else if text != nil {
                    self.send("op-host-stt", ["state": "recording", "text": d.text.text])
                }
            }
        }
    }

    /// Stops taking audio; the recognizer then delivers its final text, which ends the dictation.
    private func stopListening() {
        guard let d = dictation else { return }
        guard d.engine.isRunning else { return finish(error: nil) }
        d.engine.stop()
        d.engine.inputNode.removeTap(onBus: 0)
        d.request.endAudio()
        d.finishLive?()
    }

    /// Ends the dictation and tells the page: `done` with the text so far, or `error` with the sentence (the page keeps its text).
    private func finish(error: String?) {
        guard let d = dictation else { return }
        end(d)
        if let error { send("op-host-stt", ["state": "error", "error": error]) }
        else { send("op-host-stt", ["state": "done", "text": d.text.text]) }
    }

    private func fail(_ d: Dictation, _ why: String) {
        guard dictation === d else { return }
        end(d)
        send("op-host-stt", ["state": "error", "error": why])
    }

    private func end(_ d: Dictation?) {
        guard let d, dictation === d else { return }
        dictation = nil
        if d.engine.isRunning { d.engine.stop() }
        d.engine.inputNode.removeTap(onBus: 0)
        d.request.endAudio()
        d.task?.cancel()
        d.cancelLive?()
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    private func interrupted() {
        finish(error: "Dictation was interrupted.")
        stopSpeaking()
    }
}

/// Speaks text. Another engine replaces `AppleTTSProvider` without a change to the bridge or the page.
@MainActor protocol TTSProvider: AnyObject {
    /// Calls done exactly once: nil when the text finished or stop() ended it, else a sentence for the person.
    func speak(_ text: String, done: @escaping (String?) -> Void)
    func stop()
}

/// The system's speech, in the voice chosen in Settings, else the best installed voice for the device's language.
/// It does not use the app's audio session.
@MainActor
final class AppleTTSProvider: NSObject, TTSProvider, AVSpeechSynthesizerDelegate {
    /// The chosen voice's identifier; empty or absent is Automatic.
    nonisolated static let voiceKey = "tts.voice"

    /// Installed voices for the device's language, else for its language prefix; best quality first, then by name.
    static func voices() -> [AVSpeechSynthesisVoice] {
        let all = AVSpeechSynthesisVoice.speechVoices()
        let lang = AVSpeechSynthesisVoice.currentLanguageCode()
        var mine = all.filter { $0.language == lang }
        if mine.isEmpty {
            let prefix = String(lang.prefix { $0 != "-" })
            mine = all.filter { $0.language.hasPrefix(prefix) }
        }
        return mine.sorted { $0.quality != $1.quality ? $0.quality.rawValue > $1.quality.rawValue : $0.name < $1.name }
    }

    private let synth = AVSpeechSynthesizer()
    private var done: ((String?) -> Void)?
    private var current: AVSpeechUtterance?

    /// `appSession`: speak through the app's audio session (Voice Mode, so the loop keeps one session); false leaves it alone.
    init(appSession: Bool = false) {
        super.init()
        synth.usesApplicationAudioSession = appSession
        synth.delegate = self
    }

    func speak(_ text: String, done: @escaping (String?) -> Void) {
        stop()
        self.done = done
        let u = AVSpeechUtterance(string: text)
        current = u
        let saved = UserDefaults.standard.string(forKey: Self.voiceKey) ?? ""
        u.voice = AVSpeechSynthesisVoice(identifier: saved) ?? Self.voices().first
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

#if compiler(>=6.2)
extension VoiceController {
    @available(iOS 26, *)
    private func beginLive(_ d: Dictation, _ live: AnalyzerTranscription) {
        d.finishLive = { live.finish() }
        d.cancelLive = { live.cancel() }
        Task { [weak self] in
            do {
                try Self.activateSession(d.engine)
                try await live.start(engine: d.engine, heard: { [weak self] s, final in
                    guard let self, self.dictation === d else { return }
                    d.text.hear(s, final: final)
                    self.send("op-host-stt", ["state": "recording", "text": d.text.text])
                }, ended: { [weak self] why in
                    guard let self, self.dictation === d else { return }
                    self.finish(error: why)
                })
            } catch {
                self?.fail(d, Self.unavailable)
            }
        }
    }
}

/// One dictation through the iOS 26 speech model: microphone buffers, converted to the model's format, go in; volatile and
/// final results come out through `heard`, and `ended` once when the results end. Nothing is called after `cancel()`.
@available(iOS 26, *)
@MainActor
final class AnalyzerTranscription {
    private let transcriber: SpeechTranscriber
    private let analyzer: SpeechAnalyzer
    private let input: AsyncStream<AnalyzerInput>
    private let feed: AsyncStream<AnalyzerInput>.Continuation
    private var results: Task<Void, Never>?
    private var cancelled = false

    private init(_ transcriber: SpeechTranscriber) {
        self.transcriber = transcriber
        analyzer = SpeechAnalyzer(modules: [transcriber])
        (input, feed) = AsyncStream.makeStream(of: AnalyzerInput.self)
    }

    /// The model for the locale, or nil when the device does not have it; a supported model that is missing starts
    /// downloading for a later dictation. `fast` delivers new words about every second instead of every few, less accurately.
    static func make(locale: Locale, fast: Bool = false) async -> AnalyzerTranscription? {
        guard let locale = await SpeechTranscriber.supportedLocale(equivalentTo: locale) else { return nil }
        let transcriber = SpeechTranscriber(locale: locale, transcriptionOptions: [],
                                            reportingOptions: fast ? [.volatileResults, .fastResults] : [.volatileResults], attributeOptions: [])
        let installed = await SpeechTranscriber.installedLocales
        guard installed.contains(where: { $0.identifier(.bcp47) == locale.identifier(.bcp47) }) else {
            Task.detached { try? await AssetInventory.assetInstallationRequest(supporting: [transcriber])?.downloadAndInstall() }
            return nil
        }
        return AnalyzerTranscription(transcriber)
    }

    /// `audio` gets each microphone buffer, on the audio thread.
    func start(engine: AVAudioEngine, audio: (@Sendable (AVAudioPCMBuffer) -> Void)? = nil,
               heard: @escaping (String, Bool) -> Void, ended: @escaping (String?) -> Void) async throws {
        guard let format = await SpeechAnalyzer.bestAvailableAudioFormat(compatibleWith: [transcriber]) else {
            throw CocoaError(.featureUnsupported)
        }
        guard !cancelled else { return }
        results = Task { [weak self, transcriber] in
            do {
                for try await r in transcriber.results {
                    guard self?.cancelled == false else { return }
                    heard(String(r.text.characters), r.isFinal)
                }
                if self?.cancelled == false { ended(nil) }
            } catch {
                if self?.cancelled == false { ended(error.localizedDescription) }
            }
        }
        try await analyzer.start(inputSequence: input)
        guard !cancelled else { return }
        let node = engine.inputNode
        node.removeTap(onBus: 0)
        try Self.tap(node, to: format, feed, audio)
        engine.prepare()
        try engine.start()
    }

    /// No more audio: the model delivers its last final result, then the results end.
    func finish() {
        feed.finish()
        Task { [analyzer] in try? await analyzer.finalizeAndFinishThroughEndOfInput() }
    }

    func cancel() {
        guard !cancelled else { return }
        cancelled = true
        feed.finish()
        results?.cancel()
        Task { [analyzer] in await analyzer.cancelAndFinishNow() }
    }

    /// Runs on the audio thread. A Bluetooth or built-in mic's rate rarely matches the model's, so each buffer is converted.
    nonisolated private static func tap(_ node: AVAudioInputNode, to format: AVAudioFormat, _ feed: AsyncStream<AnalyzerInput>.Continuation,
                                        _ audio: (@Sendable (AVAudioPCMBuffer) -> Void)?) throws {
        let from = try node.tapFormat()
        let converter = from == format ? nil : AVAudioConverter(from: from, to: format)
        node.installTap(onBus: 0, bufferSize: 4096, format: from) { buffer, _ in
            audio?(buffer)
            guard let converter else { feed.yield(AnalyzerInput(buffer: buffer)); return }
            let frames = AVAudioFrameCount((Double(buffer.frameLength) * format.sampleRate / from.sampleRate).rounded(.up))
            guard let out = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: frames) else { return }
            var given = false
            var error: NSError?
            converter.convert(to: out, error: &error) { _, status in
                if given { status.pointee = .noDataNow; return nil }
                given = true
                status.pointee = .haveData
                return buffer
            }
            if error == nil, out.frameLength > 0 { feed.yield(AnalyzerInput(buffer: out)) }
        }
    }
}
#endif
#endif
