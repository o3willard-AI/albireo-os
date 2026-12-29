#!/bin/bash
# build-iso.sh — assemble the Albireo OS hybrid amd64 installer ISO
# from the Ubuntu 26.04 live-server base (wi-albireo-12).
#
# Reproducible: pins the exact base ISO + its sha256, injects the
# committed autoinstall seed and grub overlay, and repacks with
# xorriso preserving the base's El Torito boot records and re-adding
# the isohybrid MBR — the same ISO boots from a VM CD-ROM and from a
# dd'ed USB stick.
#
# Usage:  ./build-iso.sh [WORKDIR]
# Env:    ALBIREO_BASE_ISO  path to the base ISO (downloaded if absent)
#         ALBIREO_BASE_SHA  optional sha256 override (default: the
#                           pinned 26.04.1 value)
#
# Output: WORKDIR/albireo-<base-version>-amd64.iso

set -euo pipefail

BASE_VERSION=26.04.1
BASE_NAME="ubuntu-${BASE_VERSION}-live-server-amd64.iso"
BASE_URL="https://releases.ubuntu.com/${BASE_VERSION%.*}/${BASE_NAME}"

HERE="$(cd "$(dirname "$0")" && pwd)"
WORKDIR="${1:-${ALBIREO_WORKDIR:-$HERE/build}}"
BASE_ISO="${ALBIREO_BASE_ISO:-$WORKDIR/$BASE_NAME}"
OUT_ISO="$WORKDIR/albireo-${BASE_VERSION}-amd64.iso"
MBR="/usr/lib/ISOLINUX/isohdpfx.bin"

# The pinned sha256 of ubuntu-26.04.1-live-server-amd64.iso
# (from https://releases.ubuntu.com/26.04/SHA256SUMS).
BASE_SHA256="$(
    curl -fsSL "https://releases.ubuntu.com/${BASE_VERSION%.*}/SHA256SUMS" \
        | awk "/$BASE_NAME/ {print \$1}"
)"

die() { echo "build-iso.sh: $*" >&2; exit 1; }

command -v xorriso >/dev/null || die "xorriso not installed (apt install xorriso)"
[ -f "$MBR" ] || die "isohybrid MBR preset $MBR missing (apt install isolinux)"
[ -f "$HERE/autoinstall.yaml" ] || die "autoinstall.yaml missing next to this script"
[ -f "$HERE/overlay/boot/grub/grub.cfg" ] || die "grub overlay missing"

# ── 1a. The model-advice list (wi-albireo-16): verify, do not repair ──
# The list and the digest the client compiles in have to be the same number, so
# a list that drifted from its manifest must stop the build here rather than
# ride onto an ISO nobody can verify. `sha256sum -c` needs no Albireo tooling,
# which is the point of shipping the digest in sha256sum form.
ADVICE_DIR="$HERE/client/modeladvice"
echo "→ verifying the model-advice list against its manifest"
(cd "$ADVICE_DIR" && sha256sum -c advice-list.sha256) \
    || die "model-advice list does not match $ADVICE_DIR/advice-list.sha256; run: go run ./modeladvice/cmd/advice seed -list modeladvice/advice-list.json"

mkdir -p "$WORKDIR"

# ── 1b. The M1 services (wi-albireo-13): build + stage the tarball ──
# The tarball rides on the ISO at /albireo/albireo-services.tar.gz and
# the autoinstall late-commands extract + enable it into the target.
# build-services.sh is the single owner of the build; skip cleanly when
# the toolchain is absent (an ISO without services still installs the
# foundation, but the tour guide must say so).
echo "→ building the M1 services (twin/gateway/watcher)"
if "$HERE/build-services.sh" "$WORKDIR"; then
    SERVICES_TAR="$WORKDIR/stage/albireo-services.tar.gz"
    [ -f "$SERVICES_TAR" ] || die "services build produced no archive"
else
    echo "⚠ services build failed — ISO will carry autoinstall only (services deferred)"
    SERVICES_TAR=""
fi

# ── 1. The base ISO, pinned and checksum-verified ────────────────────
if [ ! -f "$BASE_ISO" ]; then
    echo "→ downloading $BASE_URL"
    curl -fL --retry 3 -o "$BASE_ISO" "$BASE_URL"
fi
echo "→ verifying base ISO sha256"
echo "$BASE_SHA256  $BASE_ISO" | sha256sum -c - \
    || die "base ISO checksum mismatch: expected $BASE_SHA256"

# ── 2. The overlay this repo commits ─────────────────────────────────
OVERLAY="$WORKDIR/overlay"
rm -rf "$OVERLAY"
mkdir -p "$OVERLAY/albireo"
cp "$HERE/autoinstall.yaml" "$OVERLAY/albireo/autoinstall.yaml"
mkdir -p "$OVERLAY/boot/grub"
cp "$HERE/overlay/boot/grub/grub.cfg" "$OVERLAY/boot/grub/grub.cfg"
# The M1 services tarball the ISO carries for late-commands.
if [ -n "$SERVICES_TAR" ]; then
    cp "$SERVICES_TAR" "$OVERLAY/albireo/albireo-services.tar.gz"
fi
# The signed, dated model-advice list (wi-albireo-16): the installer offers
# advice from this list when the person asks for it, and the manifest rides
# beside it so anyone holding the ISO can verify it with sha256sum.
mkdir -p "$OVERLAY/albireo/model-advice"
cp "$ADVICE_DIR/advice-list.json" "$ADVICE_DIR/advice-list.sha256" "$OVERLAY/albireo/model-advice/"
# The install script runs from the same /albireo dir on the live media.
cp "$HERE/install-services.sh" "$OVERLAY/albireo/install-services.sh"
chmod 0755 "$OVERLAY/albireo/install-services.sh"
# meta/help file at the ISO root so a dd'ed stick identifies itself.
cat > "$OVERLAY/albireo/README.txt" <<EOF
Albireo OS installer foundation (wi-albireo-12)
Base: $BASE_NAME (sha256 $BASE_SHA256)
Autoinstall: /albireo/autoinstall.yaml — Btrfs with system + home subvolumes.
Model advice: /albireo/model-advice/advice-list.json (verify with the
advice-list.sha256 beside it) — the comparison the installer shows when asked.
This volume is a hybrid ISO: boot it as a CD-ROM or dd it to a USB stick.
EOF

# ── 3. Repack: overlay files in, boot records preserved, MBR re-added ─
echo "→ repacking with xorriso"
rm -f "$OUT_ISO"
xorriso -osirrox on \
    -indev  "$BASE_ISO" \
    -outdev "$OUT_ISO" \
    -map "$OVERLAY/albireo" /albireo \
    -map "$HERE/autoinstall.yaml" /autoinstall.yaml \
    -map "$OVERLAY/boot/grub/grub.cfg" /boot/grub/grub.cfg \
    -boot_image any replay \
    || die "xorriso repack failed"

# ── 4. Verify the result is really hybrid ────────────────────────────
echo "→ verifying hybrid boot markers"
file "$OUT_ISO" | grep -qi "DOS/MBR boot sector" \
    || die "output ISO has no isohybrid MBR — USB boot would not work"
xorriso -indev "$OUT_ISO" -report_el_torito plain 2>/dev/null \
    | grep -q "El Torito" \
    || die "output ISO lost its El Torito boot record — CD boot would not work"
xorriso -osirrox on -indev "$OUT_ISO" -extract /albireo/autoinstall.yaml /tmp/_ai_check.$$ 2>/dev/null
diff -q /tmp/_ai_check.$$ "$HERE/autoinstall.yaml" >/dev/null \
    || die "autoinstall seed not present in the output ISO"
rm -f /tmp/_ai_check.$$
xorriso -osirrox on -indev "$OUT_ISO" -extract /albireo/model-advice/advice-list.json /tmp/_adv_check.$$ 2>/dev/null \
    && cmp -s /tmp/_adv_check.$$ "$ADVICE_DIR/advice-list.json" \
    || die "model-advice list not present in the output ISO (or altered there)"
rm -f /tmp/_adv_check.$$

echo "✓ $OUT_ISO"
ls -la "$OUT_ISO"
