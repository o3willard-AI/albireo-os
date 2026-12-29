# SBOM — reused components

Components reused as-is (per AGENTS.md: no forks, forward small fixes
upstream). Each entry records the version, purpose, why it is reused,
and its license.

## Installer foundation (wi-albireo-12)

| Component | Version | Purpose | Why reuse | License |
| --- | --- | --- | --- | --- |
| subiquity | shipped in ubuntu-26.04.1-live-server-amd64 (snap `subiquity`, git `canonical/subiquity` at 26.04.1 tag) | The install server: drives the whole disk install (identity, network, storage, bootloader) | The Milestone-5 decision (`docs/planning/milestone-5-installer.md`): the disk-install backend is subiquity as-is — we do not fork it or curtin; we drive it (autoinstall now, REST later). It wraps curtin + probert and is maintained by Canonical. | AGPL-3.0 (server) — see `LICENSE.AGPL-3` in the upstream repo |
| curtin | bundled inside the subiquity snap (canonical/curtin, 26.04 archive version) | The actual storage/install engine subiquity drives; its `type: subvolume` action creates our Btrfs `system`/`home` subvolumes | Part of the "subiquity as-is" decision; curtin is the only component that speaks curtin-storage natively — writing our own partitioner is explicitly rejected | AGPL-3.0 |
| probert | bundled inside the subiquity snap | Hardware probing (disks, network) feeding subiquity's storage/network views | Comes with subiquity; replacing it means replacing subiquity | AGPL-3.0 |
| xorriso | 1.5.6 (Ubuntu 24.04 archive: `xorriso` package) | ISO9660 manipulation: repacks the base ISO with our overlay, replaying El Torito boot records | The mastering step every Ubuntu ISO pipeline ends with; a single well-maintained userspace tool, no fork | GPL-3.0 |
| isolinux/syslinux-common | 4.06+ (Ubuntu archive: `isolinux`) | `isohdpfx.bin` — the isohybrid MBR preset xorriso uses when a base image needs one | Only relevant for from-scratch builds (our 26.04.1 base already carries a GRUB2 hybrid MBR, so the current build path does not inject it) | GPL-2.0-or-later |
| live-build | 3.0~a57-1 (Ubuntu archive) | Debian/Ubuntu live-image build framework (debootstrap + chroot + binary stages) | **Chosen, not yet used**: the tool for Wave-0 T1 when Albireo services are seeded into a fresh image (see `docs/installer-findings.md` §2 for the decision record) | GPL-3.0 |
| Ubuntu 26.04.1 live-server ISO | `ubuntu-26.04.1-live-server-amd64.iso`, sha256 `cc8a95cde20f6ced61a322420de00f10cc3c90ced545daa46cb9c1a117f1d927` | The base the foundation ISO is assembled from (pins the kernel, casper, subiquity/curtin/probert versions) | The Milestone-5 decision fixes Ubuntu 26.04 LTS as the parent OS; the official image is the supportable base | Individual components under their own licenses (Ubuntu licence manifest) |

## Installer client (wi-albireo-14)

| Component | Version | Purpose | Why reuse | License |
| --- | --- | --- | --- | --- |
| grpc-go (`google.golang.org/grpc`) | v1.76.0 (module proxy; `google.golang.org/protobuf` v1.36.6 indirect) | The transport for the client's first-boot stage: provd's only interface is gRPC over a Unix socket (`provd/internal/consts`) | The alternative is implementing HTTP/2 framing and HPACK — Huffman tables included — by hand so the client can re-implement what Canonical's own client library already does. The messages are still hand-encoded protobuf from `provd/protos/*.proto` (no code generation, no protobuf runtime). Everything else in the client is the standard library, including the `crypt(3)` SHA-512 that subiquity's `IdentityData` needs and Go does not provide. Written reason recorded in `docs/installer-client.md`. | Apache-2.0 |
| provd | `canonical/ubuntu-desktop-provision` (protos read at the 26.04 tag) | The first-boot backend the client drives: account, locale, timezone | The Milestone-5 decision: the first-boot backend is provd as-is. **Not on the live server ISO** — the client's first-boot stage has only been exercised against a stand-in so far. | GPL-3.0 (see upstream) |

## Earlier milestones (recorded for completeness)

| Component | Version | Purpose | Why reuse | License |
| --- | --- | --- | --- | --- |
| Hermes Agent | v1.1.0 (NousResearch/hermes-agent) | The agent runtime (read-only in M1; the twin is its only view) | The product's decided runtime, pinned by the technical spec §3 | Upstream repo |
| zbus | 5.19.1 (crates.io) | Rust D-Bus client for the live AT-SPI source (`--features live` only) | Raw AT-SPI over D-Bus without an AT-SPI-specific framework; optional feature, default build has zero deps | MIT OR Apache-2.0 |
| pyte | 0.8.2 (PyPI) | Terminal emulator for the pty adapter (visible lines + scrolled history) | Rendering pty bytes into a screen grid is exactly the `more` attribute's source | LGPL-3.0 |
| websockets | 12+ (PyPI) | CDP transport for the browser adapter | The DevTools protocol is JSON-RPC over websockets; the client atop is ~40 lines | BSD-3 |
| serde / serde_json | 1.x (crates.io) | The §3 strict JSON contract (`socket` feature) | `deny_unknown_fields` gives the required unknown-field rejection | MIT OR Apache-2.0 |
