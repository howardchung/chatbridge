# Stage 1: Build single Go binary using prebuilt libsignal_ffi.a.gz
FROM golang:1-bookworm AS go-builder

RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends \
    gcc g++ zlib1g-dev ca-certificates \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY lib/libsignal_ffi.a.gz /tmp/libsignal_ffi.a.gz
RUN gunzip -c /tmp/libsignal_ffi.a.gz > /usr/local/lib/libsignal_ffi.a && rm /tmp/libsignal_ffi.a.gz

COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN CGO_ENABLED=1 CGO_LDFLAGS="-L/usr/local/lib" \
    go build -tags goolm -trimpath -ldflags="-s -w" -o /chatbridge ./cmd/chatbridge

# Stage 2: Minimal runtime image for Dokku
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
