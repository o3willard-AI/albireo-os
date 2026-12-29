#!/bin/bash
# build-services.sh — build the three M1 services into a staged tarball
# the ISO carries (wi-albireo-13).
#
# twin   : cargo build --release --features live  (the live AT-SPI source
#          needs the `live` zbus path; without it twin-service can only
#          replay scripted desktops, which would fail gate 3)
# gateway: go build  (models.json is embedded: registry.go go:embed —
#          the default registry rides inside the binary; no separate
#          file to install)
# watcher: go build
#
# Output: $WORKDIR/stage/albireo-services.tar.zst with
#   bin/{twin-service,gateway,watcher}, systemd/*.service, and
#   default-config/gateway.env (documents the key path; empty by
#   default, first-boot LLM gate fills it).
#
# Usage: ./build-services.sh [WORKDIR]
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"        # installer/
REPO="$(cd "$HERE/.." && pwd)"                # repo root
WORKDIR="${1:-${ALBIREO_WORKDIR:-$HERE/build}}"
STAGE="$WORKDIR/stage"
ARCHIVE="$STAGE/albireo-services.tar.zst"

command -v cargo >/dev/null || echo "NOTE: cargo not on PATH — the twin build may fail here; it must run on a host with the Rust toolchain (or prebuilt binaries staged)."
command -v zstd >/dev/null || echo "NOTE: zstd not on PATH — falling back to tar.gz for the archive (install-services.sh accepts both)."

mkdir -p "$STAGE/bin" "$STAGE/systemd" "$STAGE/default-config"

# ── 1. twin (Rust, release, live AT-SPI) ────────────────────────────
echo "→ building twin (cargo --release --features live)"
cargo build --release --features live --manifest-path "$REPO/services/twin/Cargo.toml"
install -m 0755 "$REPO/services/twin/target/release/twin-service" "$STAGE/bin/twin-service"

# ── 2. gateway + watcher (Go) ──────────────────────────────────────
GO_BIN="$(command -v go)"   # honors PATH; on an M1 build box this is the Go >= 1.24 toolchain
echo "→ building gateway (go build, $GO_BIN)"
"$GO_BIN" build -C "$REPO/services/gateway" -o "$STAGE/bin/gateway" .
echo "→ building watcher (go build)"
"$GO_BIN" build -C "$REPO/services/watcher" -o "$STAGE/bin/watcher" .

# ── 3. systemd units (this repo's installer/systemd) ───────────────
cp "$HERE/systemd"/*.service "$STAGE/systemd/"

# ── 4. default config: the key path, unfilled ──────────────────────
# The gateway's default registry is embedded in the binary (no default
# models.json to ship). The API key path is this env file: 0640 root,
# empty by default so a fresh install has a working default and the
# first-boot LLM gate walks the operator through filling it in.
cat > "$STAGE/default-config/gateway.env" <<'EOF'
# Albireo gateway default environment (wi-albireo-13).
# The gateway reads the LLM key ONLY from here (the sole reader is
# services/gateway/config.go, EnvAPIKey). Leave empty until the
# first-boot LLM setup fills it in — an empty file is a working
# default: local models serve, cloud requests are refused with a
# clear message.
# ALBIREO_OPENROUTER_API_KEY=
# ALBIREO_TOKEN_LIMIT=
# ALBIREO_GATEWAY_ALLOWED_UIDS=
EOF

# ── 5. pack ────────────────────────────────────────────────────────
if command -v zstd >/dev/null; then
    tar -C "$STAGE" -I zstd -cf "$ARCHIVE" bin systemd default-config
else
    tar -C "$STAGE" -czf "$STAGE/albireo-services.tar.gz" bin systemd default-config
    ARCHIVE="$STAGE/albireo-services.tar.gz"
fi
echo "✓ $ARCHIVE"
tar -tf "$ARCHIVE" | sed 's/^/  /'
file "$STAGE/bin/twin-service" "$STAGE/bin/gateway" "$STAGE/bin/watcher" \
    | sed 's/^/  /'
