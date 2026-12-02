# The box plus headless WebKit, built only when page tests are selected. ENGINES=webkit,chromium adds Chromium, for the passkey package only.
# Pins are those of the old dev image (playwright-core from the npm tarball by sha256, Node from nodejs.org by sha256).
ARG BASE
FROM ${BASE}
ARG NODE_VERSION=24.22.1
ARG NODE_SHA256_AMD64=6c172a9ab6718f7b801fb5a7bd486af2ee5e32758086a04b84fcce2aa77095e6
ARG NODE_SHA256_ARM64=dbabf7a1cbf947e6059ffad2c27b80041db97dea1e553b62afdee7f13fca336e
ARG ENGINES=webkit
ARG PLAYWRIGHT_VERSION=1.64.1
ARG PLAYWRIGHT_SHA256=3af03703c967c95037454f2283f709d53ce804a4776d4219d319f5bbcc2a0185

ENV DEBIAN_FRONTEND=noninteractive PLAYWRIGHT_BROWSERS_PATH=/opt/pw-browsers
RUN apt-get update \
 && apt-get install -y --no-install-recommends curl xz-utils fontconfig fonts-liberation fonts-dejavu-core fonts-noto-core fonts-noto-color-emoji \
 && set -eu; \
    arch=$(dpkg --print-architecture); \
    case "$arch" in \
      amd64) node_sha=$NODE_SHA256_AMD64; node_arch=x64 ;; \
      arm64) node_sha=$NODE_SHA256_ARM64; node_arch=arm64 ;; \
      *) echo "unsupported arch $arch" >&2; exit 1 ;; \
    esac; \
    dl() { curl -fsSL --retry 5 -o /tmp/dl "$1" && echo "$2  /tmp/dl" | sha256sum -c - ; }; \
    mkdir -p /usr/local/node /opt/pw; \
    dl "https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-${node_arch}.tar.xz" "$node_sha"; \
    tar -xf /tmp/dl --strip-components=1 -C /usr/local/node; \
    dl "https://registry.npmjs.org/playwright-core/-/playwright-core-${PLAYWRIGHT_VERSION}.tgz" "$PLAYWRIGHT_SHA256"; \
    tar -xzf /tmp/dl --strip-components=1 -C /opt/pw; \
    rm -f /tmp/dl; \
    test -f /opt/pw/cli.js \
 && /usr/local/node/bin/node /opt/pw/cli.js install --with-deps $(echo "$ENGINES" | tr , " ") \
 && apt-get clean && rm -rf /var/lib/apt/lists/*
ENV PATH=/usr/local/node/bin:${PATH} PW_CORE=/opt/pw
