#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

LIBSIGNAL_SHA="68ba4f58a6c41553ac31c955d34d961b181e062b"

if [ ! -f "lib/libsignal_ffi.a" ]; then
  echo "==> Building libsignal_ffi.a (one-time Rust build)..."
  mkdir -p lib
  if command -v cargo >/dev/null 2>&1; then
    TMPDIR="$(mktemp -d)"
    trap 'rm -rf "$TMPDIR"' EXIT
    git clone --filter=blob:none --no-checkout https://github.com/signalapp/libsignal "$TMPDIR/libsignal"
    (cd "$TMPDIR/libsignal" && git checkout "$LIBSIGNAL_SHA" && RUSTFLAGS="-Ctarget-feature=-crt-static" cargo build -p libsignal-ffi --profile=release)
    cp "$TMPDIR/libsignal/target/release/libsignal_ffi.a" lib/libsignal_ffi.a
  else
    docker run --rm -v "$ROOT_DIR/lib:/out" rust:1-bookworm bash -c "
      set -euo pipefail
      apt-get update -qq && apt-get install -y -qq cmake protobuf-compiler clang git >/dev/null
      git clone --filter=blob:none --no-checkout https://github.com/signalapp/libsignal /src
      cd /src && git checkout $LIBSIGNAL_SHA
      RUSTFLAGS='-Ctarget-feature=-crt-static' cargo build -p libsignal-ffi --profile=release
      cp target/release/libsignal_ffi.a /out/libsignal_ffi.a
    "
  fi
fi

echo "==> Tidying Go modules..."
go mod tidy

echo "==> Building single binary ./chatbridge..."
CGO_ENABLED=1 CGO_LDFLAGS="-L$ROOT_DIR/lib" go build -tags goolm -trimpath -ldflags="-s -w" -o chatbridge ./cmd/chatbridge

echo "==> Built ./chatbridge successfully! Run './chatbridge' to start."
