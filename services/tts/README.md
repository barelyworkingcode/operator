# piper provider (tts/1)

A text-to-speech provider for `op service`: `text/plain` in, `audio/wav` out (PCM 16-bit, mono, 16 kHz for the default voice).
It wraps the standalone [piper](https://github.com/rhasspy/piper) release (MIT, CPU, no Python). The pinned release, voice revision and checksums are in `VERSION`. No model is committed.

The voice `en_US-lessac-low` is under the Blizzard 2013 licence; read the [model card](https://huggingface.co/rhasspy/piper-voices/blob/7d1912925c997866f80a3948d2122926c87a6058/en/en_US/lessac/low/MODEL_CARD) before use.

## Native install

From a checkout of this repo (Linux x86_64), under `~/voice`:

```sh
set -a; . services/tts/VERSION; set +a
repo=$PWD
mkdir -p ~/voice/tts ~/voice/voices && cd ~/voice
curl -fsSL -o piper.tgz "$PIPER_URL" && echo "$PIPER_SHA256  piper.tgz" | sha256sum -c - && tar -xzf piper.tgz && rm piper.tgz   # -> ~/voice/piper/piper
curl -fsSL -o "voices/$VOICE_NAME.onnx" "$VOICE_URL"
curl -fsSL -o "voices/$VOICE_NAME.onnx.json" "$VOICE_JSON_URL"
printf '%s  %s\n' "$VOICE_SHA256" "voices/$VOICE_NAME.onnx" "$VOICE_JSON_SHA256" "voices/$VOICE_NAME.onnx.json" | sha256sum -c -
install -m 0755 "$repo/services/tts/run.sh" ~/voice/tts/run.sh
```

## Register

```sh
op service add tts/1 --in text/plain --out audio/wav --note "piper en_US-lessac-low, CPU" --max-input 1 --timeout 120 --cmd $HOME/voice/tts/run.sh --arg --piper --arg $HOME/voice/piper/piper --arg --voice --arg $HOME/voice/voices/en_US-lessac-low.onnx
```

The shell expands `$HOME`; the command path must be absolute. The node scrubs the job's environment, so the piper binary and the voice travel as `--arg`. Run it on the node's own machine: registration is local only.

## Check it

```sh
printf 'The quick brown fox jumps over the lazy dog.\n' > fox.txt
op service test tts/1 fox.txt --out fox.wav
```

exits 0 and `fox.wav` starts with `RIFF`. With stt/1 also registered, `op service test stt/1 fox.wav` prints text that holds "quick brown fox".

## Power door

- Another voice: any `rhasspy/piper-voices` `.onnx` with its `.onnx.json` beside it; point `--voice` at the `.onnx`.
- `op service add` also takes `--timeout`, `--concurrency`, `--max-input` and `--note`.
- Job params must be `{}`; anything else exits 2.
