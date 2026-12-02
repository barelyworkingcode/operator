# whisper provider (stt/1)

A speech-to-text provider for `op service`: `audio/wav` (PCM 16-bit, mono, 16 kHz) in, `text/plain` out.
It wraps [whisper.cpp](https://github.com/ggml-org/whisper.cpp) (MIT). The pinned commit, model and
checksum are in `VERSION`. No model file is committed; the build fetches it and fails on a wrong SHA-256.

## In a container

```sh
docker build -t op-whisper:dev services/whisper
```

Start the node in a container from this image. The image holds no `op`: mount a Linux `op` build, for example `-v "$PWD/dist:/mnt:ro"` with `PATH=/mnt:$PATH`. Run `op node up`, then register inside it:

```sh
op service add stt/1 --in audio/wav --out text/plain --note "whisper tiny.en, CPU" --cmd /opt/whisper/run.sh --arg --model --arg /opt/whisper/model.bin --arg --cli --arg /opt/whisper/whisper-cli
```


## Native build

```sh
git clone https://github.com/ggml-org/whisper.cpp && cd whisper.cpp
git checkout "$(sed -n 's/^WHISPER_COMMIT=//p' /path/to/operator/services/whisper/VERSION)"
cmake -B build -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF && cmake --build build --target whisper-cli -j
sh models/download-ggml-model.sh tiny.en
```

```sh
op service add stt/1 --in audio/wav --out text/plain --note "whisper tiny.en, CPU" --cmd /path/to/operator/services/whisper/run.sh --arg --model --arg /path/to/whisper.cpp/models/ggml-tiny.en.bin --arg --cli --arg /path/to/whisper.cpp/build/bin/whisper-cli
```

The native path has no SHA-256 check on the model; compare it by hand against `VERSION`. Use absolute paths. The node scrubs the job's environment, so the model and the binary travel as `--arg`.

## Check it

```sh
op service test stt/1 clip.wav
```

prints text that holds "quick brown fox".

## Power door

- A larger model: `docker build --build-arg MODEL_URL=<url> --build-arg MODEL_SHA256=<sha256> ...`, then point `--model` at it.
- `op service add` also takes `--timeout`, `--concurrency` and `--note`.
- `language` in the job params is `auto` or two or three lowercase letters; anything else exits 2.
- GPU: the Dockerfile has a `GGML_CUDA` build argument for a later CUDA variant. It is not built or tested here.
