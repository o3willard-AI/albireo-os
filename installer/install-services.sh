#!/bin/bash
# install-services.sh — run on the LIVE system as root during the
# subiquity late-commands stage (a bare late-command: the ISO's
# /albireo is visible at /cdrom/albireo there, and the tarball path +
# the target root are argv — `curtin in-target` cannot see /cdrom).
# Extracts the staged services tarball from the install media, lays
# out the binaries + units, and enables them (symlink-only; the units
# start on first boot):
#   /usr/lib/albireo/{twin-service,gateway,watcher}
#   /etc/systemd/system/{twin-service,gateway,watcher}.service
#   /etc/albireo/gateway.env   (key path, empty by default)
#
# Roots are parameterized so this runs identically on the build host
# (for tests) and inside the target (for the install). The archive is
# plain tar.gz: gzip is in the Ubuntu live-server base, the zstd CLI
# is not guaranteed.
set -euo pipefail

ARCHIVE="${1:?usage: install-services.sh ARCHIVE.tar.gz [TARGET_ROOT]}"
ROOT="${2:-/}"
ROOT="${ROOT%/}"

BIN="$ROOT/usr/lib/albireo"
ETC="$ROOT/etc/albireo"

die() { echo "install-services.sh: $*" >&2; exit 1; }
[ -f "$ARCHIVE" ] || die "services archive not found: $ARCHIVE"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

echo "→ extracting $ARCHIVE"
if tar -I zstd -tf "$ARCHIVE" >/dev/null 2>&1; then
    tar -I zstd -xf "$ARCHIVE" -C "$WORK"
else
    tar -xzf "$ARCHIVE" -C "$WORK"
fi
[ -x "$WORK/bin/twin-service" ] || die "archive missing bin/twin-service"
[ -x "$WORK/bin/gateway" ] || die "archive missing bin/gateway"
[ -x "$WORK/bin/watcher" ] || die "archive missing bin/watcher"
# The configurator is staged by the same build (wi-albireo-17): an
# older archive would lack it. Tolerate absence (older ISO builds),
# but a present-but-uninstallable client is a hard failure.
HAVE_CLIENT=0
[ -x "$WORK/bin/albireo-configurator" ] && HAVE_CLIENT=1

echo "→ installing binaries to $BIN"
mkdir -p "$BIN"
install -m 0755 "$WORK/bin/twin-service" "$WORK/bin/gateway" "$WORK/bin/watcher" "$BIN/"
if [ "$HAVE_CLIENT" = 1 ]; then
    install -m 0755 "$WORK/bin/albireo-configurator" "$BIN/albireo-configurator"
fi

# State dir for the gateway's token countdown (gateway-state.json) AND
# the model-advice list the configurator reads. Created before the
# advice-list install below (which needs it).
mkdir -p "$ROOT/var/lib/albireo"
chown root:root "$ROOT/var/lib/albireo" 2>/dev/null || true
chmod 0755 "$ROOT/var/lib/albireo"

# The signed, dated model-advice list: ONE read path
# (AdviceListPath=/var/lib/albireo/advice-list.json in the client's
# llmsetup.go). The manifest lands beside it — modeladvice.Load
# verifies the file against the manifest next to it AND against the
# digest compiled into the client, and it matches on the FILE NAME, so
# the list is installed under the name the manifest records
# (advice-list.json, modeladvice.ListFile). Nothing renames it: an
# archive staged under another name installs no list at all, and the
# llm step says so, rather than installing a pair that cannot verify.
if [ -f "$WORK/model-advice/advice-list.json" ] && [ -f "$WORK/model-advice/advice-list.sha256" ]; then
    echo "→ installing the model-advice list to /var/lib/albireo"
    install -m 0644 "$WORK/model-advice/advice-list.json" "$ROOT/var/lib/albireo/advice-list.json"
    install -m 0644 "$WORK/model-advice/advice-list.sha256" "$ROOT/var/lib/albireo/advice-list.sha256"
else
    # Not fatal (the same posture as the client binary above), but said
    # out loud: without the list, advice mode can only fail.
    echo "NOTE: the archive carries no model-advice list; advice mode will refuse" >&2
fi

echo "→ installing systemd units"
mkdir -p "$ROOT/etc/systemd/system"
cp "$WORK/systemd"/*.service "$ROOT/etc/systemd/system/"
systemd-analyze verify "$ROOT/etc/systemd/system/"*.service >/dev/null 2>&1 || true

echo "→ default gateway config (key path, empty default)"
if [ ! -f "$ETC/gateway.env" ]; then
    mkdir -p "$ETC"
    install -m 0640 "$WORK/default-config/gateway.env" "$ETC/gateway.env"
fi

# Runtime dir owned at runtime by systemd (RuntimeDirectory=albireo);
# a static /run/albireo is a fallback for the first boot before tmpfs
# mounts settle. Sockets are created there by the units.
mkdir -p "$ROOT/run/albireo"
chmod 0755 "$ROOT/run/albireo"

echo "→ enabling services (symlink-only; the units start on first boot)"
if [ "$ROOT" = "/" ]; then
    systemctl daemon-reload
    systemctl enable twin-service.service gateway.service watcher.service
    # The configurator runs on first boot after the gateway (the LLM
    # gate talks over the gateway's socket). Multi-user target: on a
    # server install there is no provd socket and no graphical session,
    # so the unit is deliberately NOT gated on graphical-session —
    # the llm/verify/finish steps need only the gateway + loopback.
    if [ "$HAVE_CLIENT" = 1 ]; then
        systemctl enable albireo-configurator.service
    fi
else
    # --offline under a chroot-style target root; `enable` is symlink-only.
    systemctl --root="$ROOT" enable twin-service.service gateway.service watcher.service
    if [ "$HAVE_CLIENT" = 1 ]; then
        systemctl --root="$ROOT" enable albireo-configurator.service
    fi
fi

# Smoke the binaries are present and runnable (exit codes, not
# services): the units themselves start at first boot.
for b in "$BIN/twin-service" "$BIN/gateway" "$BIN/watcher"; do
    [ -x "$b" ] || die "$b missing after install"
done
if [ "$HAVE_CLIENT" = 1 ]; then
    [ -x "$BIN/albireo-configurator" ] || die "albireo-configurator missing after install"
fi

echo "✓ services installed under $ROOT"
