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
# Output: $WORKDIR/stage/albireo-services.tar.gz with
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
# Plain tar.gz, deliberately: the Ubuntu live-server environment ships
# gzip but not the zstd CLI, so a .tar.zst would risk failing extraction
# at install time. The ~100 MB+ binaries compress less well than zstd
# but the ISO has room (wi-albireo-13-fix).
ARCHIVE="$STAGE/albireo-services.tar.gz"

command -v cargo >/dev/null || echo "NOTE: cargo not on PATH — the twin build may fail here; it must run on a host with the Rust toolchain (or prebuilt binaries staged)."
command -v gzip >/dev/null || echo "NOTE: gzip not on PATH — the tarball needs it (it is on the Ubuntu live-server base)."

mkdir -p "$STAGE/bin" "$STAGE/systemd" "$STAGE/default-config" "$STAGE/model-advice"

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

# ── 2b. the configurator client (wi-albireo-17) ───────────────────
# The thin localhost web configurator (drives subiquity + provd; the
# gateway-driven LLM gate talks over /run/albireo/gateway.sock, which
# is the gateway unit's socket). go build of the EXISTING client —
# no new module.
echo "→ building albireo-configurator (installer/client)"
"$GO_BIN" build -C "$REPO/installer/client" -o "$STAGE/bin/albireo-configurator" .

# ── 2c. the signed, dated model-advice list (wi-albireo-16) ────────
# Staged beside (not inside) the binary, under the names the trust
# chain itself uses: llmsetup.go reads
# AdviceListPath=/var/lib/albireo/advice-list.json at install time, and
# modeladvice.VerifyDigests matches the file's base name against the
# one recorded in advice-list.sha256 — so the list MUST arrive as
# advice-list.json. Renaming it (wi-albireo-17 staged it as
# model-advice.json) makes verification fail with "records a digest for
# advice-list.json, not model-advice.json". The client ALSO embeds a
# copy (bound to the build), but the on-disk list is the path the
# first-boot LLM step consults.
mkdir -p "$STAGE/model-advice"
cp "$REPO/installer/client/modeladvice/advice-list.json" "$STAGE/model-advice/advice-list.json"
cp "$REPO/installer/client/modeladvice/advice-list.sha256" "$STAGE/model-advice/advice-list.sha256"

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

# ── 5. pack (plain tar.gz — gzip is in the Ubuntu live-server base;
#     the zstd CLI is not guaranteed there) ─────────────────────────
tar -C "$STAGE" -czf "$ARCHIVE" bin systemd default-config model-advice
echo "✓ $ARCHIVE"
tar -tf "$ARCHIVE" | sed 's/^/  /'
file "$STAGE/bin/twin-service" "$STAGE/bin/gateway" "$STAGE/bin/watcher" \
    "$STAGE/bin/albireo-configurator" | sed 's/^/  /'
