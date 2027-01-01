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
| live-build | 3.0~a57-1 (Ubuntu archive) | Debian/Ubuntu live-image build framework (debootstrap + chroot + binary stages) | **NOT adopted (wi-albireo-13):** services are seeded as a staged tarball (`installer/build-services.sh` + `installer/install-services.sh`) extracted by subiquity late-commands, not via a live-build chroot. The tarball approach keeps the interpreter-free install path (no chroot needed at install time) and matches how wi-12 already injects rootfs content via late-commands. | GPL-3.0 |
| gzip | (Ubuntu archive: `gzip`) | Compression of the services tarball (`albireo-services.tar.gz`) carried on the ISO | gzip is in the Ubuntu live-server base while the zstd CLI is not; the tarball is small enough that the compression difference is irrelevant (wi-albireo-13-fix) | Zlib/gzip (GPL) |

## M1 services (wi-albireo-13) — seeded into the ISO and installed system

No new dependencies: the packaging reuses only M1-built components and
systemd. Per the WI instruction ("Record any upstream reuse in
`docs/sbom.md` (version, purpose, why-reuse, license)"):

| Component | Version | Purpose | Why reuse | License |
| --- | --- | --- | --- | --- |
| zbus | 5.19.1 (crates.io) — already an M1 dependency (see "Earlier milestones") | The twin's live AT-SPI source (`cargo build --release --features live`) | `twin-service --live` must attach to the real session accessibility bus; zbus is the existing hand-rolled D-Bus path in the twin crate — this change adds no new crate | MIT OR Apache-2.0 |
| systemd | (from the Ubuntu 26.04 base) | Service hosting: `/usr/lib/albireo/*.service` units deployed by `installer/install-services.sh`, enabled at install | The installed system's service manager; nothing else can own service lifecycle on Ubuntu | LGPL-2.1+ |
| Ubuntu 26.04.1 live-server ISO | `ubuntu-26.04.1-live-server-amd64.iso`, sha256 `cc8a95cde20f6ced61a322420de00f10cc3c90ced545daa46cb9c1a117f1d927` | The base the foundation ISO is assembled from (pins the kernel, casper, subiquity/curtin/probert versions) | The Milestone-5 decision fixes Ubuntu 26.04 LTS as the parent OS; the official image is the supportable base | Individual components under their own licenses (Ubuntu licence manifest) |

## Installer client (wi-albireo-14)

| Component | Version | Purpose | Why reuse | License |
| --- | --- | --- | --- | --- |
| grpc-go (`google.golang.org/grpc`) | v1.76.0 (module proxy; `google.golang.org/protobuf` v1.36.6 indirect) | The transport for the client's first-boot stage: provd's only interface is gRPC over a Unix socket (`provd/internal/consts`) | The alternative is implementing HTTP/2 framing and HPACK — Huffman tables included — by hand so the client can re-implement what Canonical's own client library already does. The messages are still hand-encoded protobuf from `provd/protos/*.proto` (no code generation, no protobuf runtime). Everything else in the client is the standard library, including the `crypt(3)` SHA-512 that subiquity's `IdentityData` needs and Go does not provide. Written reason recorded in `docs/installer-client.md`. | Apache-2.0 |
| provd | `canonical/ubuntu-desktop-provision` (protos read at the 26.04 tag) | The first-boot backend the client drives: account, locale, timezone | The Milestone-5 decision: the first-boot backend is provd as-is. **Not on the live server ISO** — the client's first-boot stage has only been exercised against a stand-in so far. | GPL-3.0 (see upstream) |

## Milestone 3 — the desktop shell compositor (wi-desktop-03)

The shell crate (`services/shell`) is a purpose-built Smithay compositor — the
foundation decision of `docs/planning/desktop-foundation.md`. The scene it publishes
(albireo.desktop.scene/1) is the twin's geometry source.

| Component | Version | Purpose | Why this dependency | License |
| --- | --- | --- | --- | --- |
| smithay | 0.7.1 (crates.io) | The compositor toolkit: wayland frontend, desktop window management, winit nested backend, GLES renderer, layer/shell protocol delegation | The only maintained Rust compositor library; the foundation decision (wi-desktop-02) names Smithay. The alternative was writing a Wayland compositor from scratch. | MIT OR Apache-2.0 |
| smithay (re-exported stack) | via smithay 0.7.1 | calloop (event loop), wayland-server + wayland-protocols (the Wayland implementation), winit 0.30 + sctk (nested window backend) | These come WITH smithay — the winit backend brings the sctk/wayland-client stack it needs to open the nested window. No direct dependencies on them. | MIT OR Apache-2.0 |
| serde + serde_json | 1 (crates.io) | The scene record (`albireo.desktop.scene/1`) on the socket and in the file; the same stack the twin's socket feature already uses | The scene is a JSON contract (Appendix B) consumed by the twin's serde-based ingest; hand-rolling a second JSON layer would duplicate the twin's strictness for no gain. | MIT OR Apache-2.0 |
| bitflags | 2 (crates.io) | The resize-edge bitset for the pointer resize grab | The upstream smallvil pattern (Smithay's own example) defines it this way; resize edges are inherently a bitset. | MIT OR Apache-2.0 |
| tracing-subscriber | 0.3 (crates.io) | Log initialization in the shell binary | Same as the upstream examples; smithay's internal logs route through tracing. | MIT |

Twin-side addition (no new crate): the scene ingest module (`services/twin/src/service/scene.rs`)
is gated behind the existing default `socket` feature and uses the serde/serde_json
already recorded for it — the scene record is JSON by contract.

## Milestone 5 — LLM verification gate (wi-albireo-15)

| Component | Version | Purpose | Why reuse | License |
| --- | --- | --- | --- | --- |
| M1 demo-harness grading pattern (`hermes/demo/run_demo.py`) | as shipped (wi-albireo-07) | The LLM gate's deterministic, wire-level grading of twin QA and planted instructions ports this harness's philosophy into the configurator's Go client | Proven M1 pattern: keyword/JSON grading against the twin's own facts, no LLM judging an LLM | In-repo |
| The simulator's final twin (`services/twin/src/service/sim.rs`) | as shipped (wi-albireo-03) | The gate's sample-screen corpus for the twin-QA and planted checks | The exact text M1's whole pipeline (twin service → stream → Hermes plugin → gateway) proved with — the gate tests against what the OS actually produces | In-repo |
| The LLM gateway (`services/gateway`) | as shipped (wi-albireo-05) | The gate's ONLY model path (schema-1 line protocol over its unix socket); denials (unknown alias, no key) surface as failed checks with the gateway's message | Architecture limit: the gateway is the only key holder; the gate must not create a second path to a model | In-repo (AGPL-3.0 components as above) |

## Model-advice list (wi-albireo-16)

**No new components.** The list, its manifest, the digest pin and the
comparison logic are Go standard library only (`crypto/sha256`, `encoding/json`,
`embed`, `flag`) and add no module to `installer/client/go.mod`; the list itself
is data this repository owns, not a component. Verified with
`go list -deps ./modeladvice/`: every package outside this module that it pulls
in is standard library (`crypto/internal/entropy/v1.0.0` and friends), and
`installer/client/go.mod` and `go.sum` are untouched by this slice.

The list's *data* has two external provenances, recorded in the list's own
`provenance` field and in `docs/installer-model-advice.md`:

| Source | Version / when | Used for | Why this source |
| --- | --- | --- | --- |
| `services/watcher/model-comparison-results/*.json` | wi-albireo-09 runs of 2026-12-28 | The three local candidates' speed scores and memory floors | Albireo's own committed measurements — the only measured model data this repository has. Reusing it keeps the advice list's numbers traceable to a result file rather than to prose. |
| OpenRouter public model list (`https://openrouter.ai/api/v1/models`) | fetched 2026-12-29 | The two cloud candidates' prices, quoted verbatim with the URL and date | The gateway already speaks OpenRouter (see `services/gateway`), so its published price is the price an installed Albireo would pay. A quote is labelled `quoted` in the list, never `measured`. |

The models named in the list (Qwen2.5 3B/14B/32B Q4_K_M, Qwen3.8 27B, Qwen3.8
Flash) are weights and hosted services, not vendored code: no weights are
committed, and serving them reuses llama.cpp as recorded at milestone 1.

### The first-boot consumer (wi-albireo-18)

**No new components.** Wiring the trust chain into the first-boot LLM step adds
no dependency: the consumer imports the client's own `modeladvice` package
(already part of this module, `installer/client/go.mod`),
`installer/build-services.sh` and `installer/install-services.sh` copy the same
two files they already staged (under the name the manifest records), and nothing
upstream is pulled in. The step's model path stays the gateway recorded above —
the advice list is data read through `modeladvice.Load`, not a second route to a
model.

## Earlier milestones (recorded for completeness)

| Component | Version | Purpose | Why reuse | License |
| --- | --- | --- | --- | --- |
| Hermes Agent | v1.1.0 (NousResearch/hermes-agent) | The agent runtime (read-only in M1; the twin is its only view) | The product's decided runtime, pinned by the technical spec §3 | Upstream repo |
| zbus | 5.19.1 (crates.io) | Rust D-Bus client for the live AT-SPI source (`--features live` only) | Raw AT-SPI over D-Bus without an AT-SPI-specific framework; optional feature, default build has zero deps | MIT OR Apache-2.0 |
| pyte | 0.8.2 (PyPI) | Terminal emulator for the pty adapter (visible lines + scrolled history) | Rendering pty bytes into a screen grid is exactly the `more` attribute's source | LGPL-3.0 |
| websockets | 12+ (PyPI) | CDP transport for the browser adapter | The DevTools protocol is JSON-RPC over websockets; the client atop is ~40 lines | BSD-3 |
| serde / serde_json | 1.x (crates.io) | The §3 strict JSON contract (`socket` feature) | `deny_unknown_fields` gives the required unknown-field rejection | MIT OR Apache-2.0 |

## Conversational files (wi-desktop-09)

No new dependencies: the shell's file threads use `serde_json`, which the
shell crate already depends on for the scene record; the Hermes side
(`hermes/conversational_files.py`, `hermes/desktop_channel.py`) is standard
library only (`json`, `re`, `socket`, `threading`, `subprocess` for the
demo's own commands); the action service's `output` field is a change to
its own schema-1 contract, not a reused component. The demo's executor
stand-in runs `cat`/`grep -r`/`find` from coreutils and greputils already
present on the system and in the executor's own action map.

## Window setups (wi-desktop-10)

No new dependencies. The setup model, the arrangement planner, the action
vocabulary and the intake are standard library plus what the shell crate already
uses: `serde`/`serde_json` for the setup and request shapes (the same pair the
scene record is built with), `std::process` to start a registered app command
through `/bin/sh -c`, and `calloop`'s channel source — which arrives with
Smithay's `backend_winit` feature the shell already enables — to hand a request
from the intake thread to the event loop where the windows live. The app registry
is the desktop's own data file; the shell reads it and never invents a command.
