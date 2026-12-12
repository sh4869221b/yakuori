FROM ubuntu:24.04
# strace and python3 are test-only prerequisites for the offline observer
# (ci/offline.py, its self-test and the model-free matrices in ci/verify.sh).
# Ubuntu 24.04 provides strace 6.8 with --kill-on-exit; bookworm's 6.1 lacks it.
# No native build prerequisite is added; the fail-closed check below stays.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl python3 strace \
    && rm -rf /var/lib/apt/lists/*
RUN curl -fsSL https://go.dev/dl/go1.27.3.linux-amd64.tar.gz -o /tmp/go.tar.gz \
    && echo '65efbc80fdc1fa2cd2631cad5b481777a68e8725f34e89f50fc6ac714e379b40  /tmp/go.tar.gz' | sha256sum -c - \
    && tar -xzf /tmp/go.tar.gz -C /usr/local && rm /tmp/go.tar.gz
ENV PATH="/usr/local/go/bin:${PATH}" CGO_ENABLED=0 GOTOOLCHAIN=local
WORKDIR /src
COPY . .
# Fail closed if this image ever gains native build prerequisites.
RUN for tool in cc gcc g++ c++ clang clang++ cmake; do \
      if command -v "$tool"; then exit 1; fi; done \
    && test ! -e /usr/include/sqlite3.h \
    && test ! -e /usr/local/include/sqlite3.h
RUN sh ci/verify.sh
# Compile both resident backends without a native toolchain or a GPU driver.
RUN go build -tags cuda,gpu -o /yakuori-gpu ./cmd/yakuori
# Required compile-only CPU checks reuse the ARM64 dependencies built by the
# full common gate above. These binaries are never executed; the independent
# linux-cpu-gguf job retains every amd64 model-required inference check, and
# CI complete requires both jobs to succeed.
RUN GOOS=linux GOARCH=arm64 go build -o /cpuspike-arm64 ./tools/cpuspike \
    && GOOS=linux GOARCH=arm64 go test -c -tags cpusmoke -o /cpu-wrapper-smoke-arm64.test ./internal/inference/native \
    && GOOS=linux GOARCH=arm64 go test -c -tags cpusmoke -o /w3-cpu-smoke-arm64.test ./internal/cli
