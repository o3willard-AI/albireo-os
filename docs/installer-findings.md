# Installer findings — wi-albireo-12 (foundation slice)

Scope: build a hybrid amd64 ISO from the Ubuntu 26.04 base and drive
subiquity for a non-interactive Btrfs disk install (`system` + `home`
subvolumes + bootloader). No Albireo services, no thin client — those
are later waves in `docs/planning/milestone-5-installer.md`.

Verified against subiquity's actual source at
`github.com/canonical/subiquity` (cloned, read) and a real ISO build
run on the lab box (Ubuntu 24.04, xorriso 1.5.6, live-build 3.0~a57).

## 1. The subiquity REST surface

subiquity's API is defined by annotated Python classes in
`subiquity/common/apidef.py` (the `@api` decorator in
`subiquity/common/api/defs.py` maps class trees to REST paths; the
server binds a Unix socket at `/run/subiquity/socket` —
`subiquity/common/api/server.py: make_server_at_path`). The paths
below are the foundation-relevant subset, enumerated from the source:

**Control flow (what a driven install hits, in order):**
- `GET /meta/status` — installer state (allowed before start; the
  client polls this to know when each controller is ready).
- `POST /meta/mark_configured` — mark endpoint_names configured.
- `POST /meta/confirm` — confirm the install should proceed.
- `POST /shutdown` — reboot/poweroff at the end.
- `GET+POST /refresh`, `GET /refresh/progress` — installer snap refresh.

**Answers to the seven-step install flow:**
- `GET+POST /locale`, `/keyboard` (+ `/keyboard/needs-toggle`,
  `/keyboard/steps`, `/keyboard/input-source`), `/network` (+
  `/network/has-network`, `/network/set-static-config`,
  `/network/enable-dhcp`, …), `/timezone`, `/source`, `/mirror` (+
  `/mirror/check-mirror/{start,progress,abort}`), `/identity` (+
  `/identity/validate-username`), `/ssh` (+ `/ssh/fetch-id`),
  `/ubuntu-pro` (token/contract flow), `/drivers`, `/codecs`.

**Storage (the disk-install core):**
- `GET+POST /storage` (v1) and `GET+POST /storage/v2` — the full
  config in/out.
- `/storage/v2/guided` `GET+POST` — guided layouts
  (`AUTOINSTALL_LAYOUT_CAPABILITIES` in
  `subiquity/server/controllers/storage.py` accepts `lvm`, `zfs`,
  `btrfs`).
- `/storage/v2/{reformat-disk, add-boot-partition, add-partition,
  delete-partition, edit-partition, reset, ensure-transaction, …}`.

**Guided `btrfs` layout ≠ our layout.** The docs are explicit
(`doc/reference/autoinstall-reference.rst:633`): *"The btrfs layout
creates a btrfs filesystem with `@` and `@home` subvolumes, mounted at
`/` and `/home`."* The product spec needs subvolumes named `system`
and `home` — so the guided layout is **not** used. Instead the
autoinstall carries an explicit curtin-style `storage.config` (the
autoinstall docs: *"the installer allows storage configuration to be
done using a syntax that is a superset of that supported by curtin"*),
using curtin's first-class `type: subvolume` action
(`curtin/storage_config.py: 'subvolume': StorageConfig(type='subvolume',
schema=schemas.SUBVOLUME)`; the handler in `curtin/commands/block_meta.py:
subvolume_handler` calls `btrfs_subvolume_create`). The committed
`installer/autoinstall.yaml` does exactly this: GPT disk → 1G EFI
partition (fat32, `grub_device`) → rest-of-disk btrfs → curtin
`subvolume` actions `system` and `home` → mounts at `/` and `/home`
with `subvol=system` / `subvol=home`.

**WS:** there is also a websocket (`/ws`) for streaming events;
irrelevant to the foundation slice.

## 2. live-build vs ubuntu-image — the decision

**Decision: neither for this slice; xorriso repack of the official
26.04.1 live-server base. live-build is the tool for the later waves**
(when we seed Albireo services into a fresh image), **ubuntu-image is
rejected outright.** Reasons, measured:

- **ubuntu-image** builds snap-based images (Ubuntu Core / classic via
  gadget snaps) and outputs `img`-style disk images, not classic
  hybrid installer ISOs with casper/subiquity plumbing. Wrong tool
  category for a subiquity-driven classic install.
- **live-build** is what Ubuntu's own `livecd-rootfs` pipeline wraps —
  the right category — but it builds from a debootstrap'd chroot up.
  Reproducing the live-server boot stack (casper initramfs hooks,
  subiquity snap wiring, GRUB + El Torito layout) in a from-scratch
  live-build tree is a multi-week engineering project, not a
  foundation slice, and every divergence would be ours to debug.
- **The repack** keeps the vendor-maintained boot stack byte-identical
  (a support and security surface Ubuntu maintains), is reproducible
  (pinned base version + sha256), and produces a genuinely hybrid
  image — the base ISO already carries the GRUB2 isohybrid MBR and
  dual BIOS+UEFI El Torito records, which xorriso's
  `-boot_image any replay` preserves verbatim into our output.

## 3. The build recipe (committed as `installer/build-iso.sh`)

```
./installer/build-iso.sh [WORKDIR]
```

1. Downloads (once) `ubuntu-26.04.1-live-server-amd64.iso` from
   releases.ubuntu.com and verifies its sha256 against the official
   SHA256SUMS (also pinned in the script).
2. Stages the overlay this repo commits:
   - `installer/autoinstall.yaml` → `/albireo/autoinstall.yaml` on
     the ISO root.
   - `installer/overlay/boot/grub/grub.cfg` → the boot menu: the
     default entry passes `autoinstall ds=nocloud;s=/cdrom/albireo/`
     so subiquity runs non-interactively against the seed; a stock
     "Try or Install" entry remains for manual boots.
   - `/albireo/README.txt` identifying the stick.
3. Repacks with `xorriso` (`-indev base -outdev out -map overlay …
   -boot_image any replay`) — the boot records are replayed, not
   rebuilt.
4. Self-verifies the output: `file` must report a DOS/MBR boot sector,
   `xorriso -report_el_torito` must show both boot images, and the
   embedded autoinstall must byte-match the committed one.

**What the ISO contains** (read back from the built image): the
Ubuntu 26.04.1 live-server stack (casper initramfs, subiquity,
curtin, probert — reused as-is), our `/albireo/` seed directory, and
our grub.cfg replacing the stock one. Nothing else differs from the
sha256-verified base.

**Real run on the lab box:** the script produced
`albireo-26.04.1-amd64.iso` (2,927,296,512 bytes);
`file` → "ISO 9660 CD-ROM filesystem data (DOS/MBR boot sector)
'Ubuntu-Server 26.04.1 LTS amd64' (bootable)";
El Torito report → BIOS image (`/boot/grub/i386-pc/eltorito.img`,
grub2-boot-info) + UEFI image (10296 sectors), both replayed.

## 4. The Btrfs subvolume layout the install produces

| Mount | Subvolume | fstab entry |
| --- | --- | --- |
| `/` | `system` | `defaults,subvol=system` |
| `/home` | `home` | `defaults,subvol=home` |
| `/boot/efi` | (fat32 partition) | vfat |

`btrfs subvolume list /` on the installed system is therefore
expected to show `system` and `home` (gate 4). The autoinstall also
installs `btrfs-progs` (so the gate command exists on the installed
system), writes `/etc/albireo-release` as a foundation marker, and
enables ssh for gate checks.

## 5. How to boot the result (VM)

```
# Proxmox: create a VM (BIOS or UEFI), attach the ISO as CD-ROM, boot.
# It autoinstalls after the 3s grub timeout and reboots into the
# installed system.  Check from the VM console or via ssh (user:
# albireo):  btrfs subvolume list /
```

This box has no KVM/qemu, so the boot+install gates (3, 4) need
Hephaestus's Proxmox pass — the ISO, script and config are the
committed artifacts awaiting it. What *was* verified locally: the
build runs end-to-end, and the output image carries the hybrid markers
and the seeded autoinstall byte-identically.

## 6. Notes for the reviewer

- The grub overlay's kernel path resolves the same way the stock file
  does (`$bootfile` with a `/cdrom` fallback); UEFI and BIOS both use
  the same grub.cfg.
- xorriso dropped the `partition_offset` and `system_area` re-add
  attempts with an explicit failure: the base ISO's first sector is
  already an MBR for GRUB2 patching, and `-boot_image any replay`
  preserves it — the script's final form is replay-only, which is why
  the hybrid checks pass without any manual MBR surgery.
- `installer/build/` is gitignored (ISO artifacts don't belong in git).
