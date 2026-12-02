# whisper.cpp speech-to-text provider for op services (stt/1).
# Build:  docker build -t op-whisper:dev services/whisper
# Values below match VERSION. A wrong MODEL_SHA256 fails the build.
# A larger model: --build-arg MODEL_URL=... --build-arg MODEL_SHA256=... .
# GPU (later, not built here): --build-arg GGML_CUDA=ON on a CUDA base image.

FROM debian:trixie-slim AS build
ARG WHISPER_COMMIT=48f628a84833905ee4a0658ee6d4a5c915ce1997
ARG MODEL_URL=https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-tiny.en.bin
ARG MODEL_SHA256=921e4cf8686fdd993dcd081a5da5b6c365bfde1162e72b08d75ac75289920b1f
ARG GGML_CUDA=OFF
RUN apt-get update && apt-get install -y --no-install-recommends \
        build-essential cmake git ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
RUN git init -q . \
    && git remote add origin https://github.com/ggml-org/whisper.cpp.git \
    && git fetch -q --depth 1 origin "${WHISPER_COMMIT}" \
    && git checkout -q FETCH_HEAD \
    && test "$(git rev-parse HEAD)" = "${WHISPER_COMMIT}"
RUN cmake -B build -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
        -DGGML_NATIVE=OFF -DWHISPER_BUILD_TESTS=OFF -DWHISPER_BUILD_EXAMPLES=ON -DGGML_CUDA=${GGML_CUDA} \
    && cmake --build build --target whisper-cli -j"$(nproc)"
RUN mkdir -p /opt/whisper \
    && cp build/bin/whisper-cli /opt/whisper/whisper-cli \
    && curl -fsSL -o /opt/whisper/model.bin "${MODEL_URL}" \
    && echo "${MODEL_SHA256}  /opt/whisper/model.bin" | sha256sum -c -

FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends libgomp1 \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /opt/whisper /opt/whisper
COPY run.sh /opt/whisper/run.sh
RUN chmod 0755 /opt/whisper/run.sh /opt/whisper/whisper-cli \
    && useradd --system --no-create-home --home-dir /nonexistent whisper
USER whisper
