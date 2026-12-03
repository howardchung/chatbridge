# Stage 1: Build libsignal_ffi.a for mautrix-signal (cached across deploys)
FROM rust:1-bookworm AS rust-builder

RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends \
    cmake protobuf-compiler clang git ca-certificates \
    && rm -rf /var/lib/apt/lists/*

ARG LIBSIGNAL_SHA=68ba4f58a6c41553ac31c955d34d961b181e062b
RUN git clone --filter=blob:none --no-checkout https://github.com/signalapp/libsignal /libsignal \
    && cd /libsignal \
    && git checkout "${LIBSIGNAL_SHA}" \
    && RUSTFLAGS="-Ctarget-feature=-crt-static" cargo build -p libsignal-ffi --profile=release

# Stage 2: Build single Go binary (Discord + Messenger + Signal + /setup API)
FROM golang:1-bookworm AS go-builder

RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends \
    gcc g++ zlib1g-dev ca-certificates \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY --from=rust-builder /libsignal/target/release/libsignal_ffi.a /usr/local/lib/libsignal_ffi.a
COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN CGO_ENABLED=1 CGO_LDFLAGS="-L/usr/local/lib" \
    go build -tags goolm -trimpath -ldflags="-s -w" -o /chatbridge ./cmd/chatbridge

# Stage 3: Minimal runtime image for Dokku
FROM debian:bookworm-slim

RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends \
    ca-certificates zlib1g libstdc++6 \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /data /app/seed-data

COPY --from=go-builder /chatbridge /usr/local/bin/chatbridge
COPY forwards.json /app/forwards.json
COPY web/ /app/web/
COPY data/ /app/seed-data/

WORKDIR /app
ENV DATA_DIR=/data
ENV SEED_DATA_DIR=/app/seed-data
ENV FORWARDS_FILE=/app/forwards.json
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/chatbridge"]
