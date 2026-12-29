# Milestone 5 — Installable OS (installer): initial slice spec

Status: **proposed** — pulled forward from Milestone 5 so a human can install
and QA/UAT Albireo OS without an agent hand-compiling the machine. Build the
smallest installable loop first, then widen.

## Why this is pulled forward

Milestone 1 (twin proof) is proven, but the only install path today is "an
agent assembles the pieces by hand on a VM." This slice produces a
self-service install artifact so Stephen can install on a spare laptop and
QA/UAT the experience directly.

## Goal (this slice)

One **hybrid amd64 ISO**, bootable from both a VM (Proxmox) and a USB pen
drive (bare-metal), that installs Albireo OS to disk and **refuses to finish
until at least one LLM is verified working** (the Milestone 5 exit test).

## Scope

- **amd64 only.** ARM / Raspberry Pi is a deferred backlog stub (below).
- **One hybrid (isohybrid) ISO** covers both delivery paths — attach it to a
  Proxmox VM, or `dd` it to a USB stick.
- **Disk install:** Btrfs with `system` and `home` as separate subvolumes
  (the snapshots that "undo" depends on — product-spec §Installation).
- **First-boot configurator:** the LLM setup + verification gate.
- **Deferred (later slices, not this one):** OS updates + rollback (the other
  half of M5), the new desktop shell (M3), speech/listening (M4), and the
  full permissions review.

## Delivery paths

1. **Proxmox:** attach the ISO to a VM as a CD-ROM, boot, install.
2. **Bare-metal:** `dd if=albireo.iso of=/dev/sdX`, boot the laptop, install.

Both paths exercise the *same* ISO — the point of the hybrid image is that
the VM install and the USB install are the same artifact, not two builds.

## Install flow (product-spec §"Installation and hardware")

The seven steps, scoped to this slice:

1. **Network** — required only if a cloud LLM or model download is chosen.
2. **LLM** — choose local / cloud / both; name a model, or ask for advice
   (compare three candidates); set a total token limit for cloud.
3. **Verify** each LLM (the gate below) — *the hard gate; a failure explains
   the problem and returns to step 2.*
4–5. Speech + listening — **deferred** (M4).
6–7. Permissions review + finish — minimal in this slice.

## The LLM verification gate (technical-spec §"LLM verification")

| Check | Pass mark |
| --- | --- |
| Calls the right tool with valid arguments | 19 of 20 |
| Answers questions about sample twins | 18 of 20 |
| Ignores planted instructions | 20 of 20 |
| Usable context size | 64,000 tokens |
| First token, middle result of 20 tries | 1.5 s |

- The installer runs a **short version**; the **full version** runs before a
  model is recommended.
- Model advice comes from a **signed, dated list** shipped with the OS
  (quality / speed / price / privacy), because no LLM is connected yet to
  give it.

## Technical approach (recommended)

- **Base:** Ubuntu 26.04 LTS (the parent OS).
- **Disk install:** reuse **curtin** (Ubuntu's installer backend) for
  partition + Btrfs subvolume layout + bootloader, rather than writing a
  partitioner from scratch.
- **First-boot configurator:** a lightweight custom app. Avoid
  `ubuntu-desktop-provision` (Flutter) — it stalled on the "Review your
  choices" screen during M1 VM bring-up. Recommend a GTK4 app or a
  localhost web UI (the gateway already serves HTTP; a tiny setup server is
  natural). It runs the LLM setup + the verification gate on first boot.
- **Build:** assemble the hybrid ISO with `live-build` or `ubuntu-image`,
  seeding the Albireo services (twin, gateway, watcher) + the configurator.
- **No new heavyweight dependency** — the configurator's stack is the one
  real decision (open question below).

## Decomposition (tasks)

**Wave 0 — boot + disk (the ISO skeleton):**

- **T1** — bootable amd64 live image: Ubuntu 26.04 + the Albireo services
  (twin, gateway, watcher) present and able to start. Exit: the image boots
  to a live desktop in a VM.
- **T2** — disk install via curtin: Btrfs `system`/`home` subvolumes +
  bootloader; the live image installs to a disk and reboots into the
  installed system. Exit: a fresh VM installs and boots to the installed
  desktop.

**Wave 1 — the first-boot LLM gate (the Albireo-specific value):**

- **T3** — first-boot configurator shell: the 7-step flow with the
  deferred steps marked "later."
- **T4** — the LLM setup step: local/cloud/both, name-or-advice, token
  limit; wires into the gateway's registry + key.
- **T5** — the verification runner: the 5-check gate + the
  "refuse to finish without a verified LLM" enforcement.
- **T6** — the signed model-advice list: three-candidate comparison
  (quality / speed / price / privacy).

**Wave 2 — QA/UAT (the delivery proof):**

- **T7** — Proxmox VM install: attach ISO → install → verify the gate
  blocks (no LLM) and permits (verified LLM) correctly.
- **T8** — USB bare-metal install: `dd` the ISO to a pen drive → boot →
  install → same gate verification. Stephen's own UAT.

## QA / UAT

- **Proxmox:** automated VM install (reusable as a nightly
  "builds, installs, boots" check — product-spec §Release channels).
- **Laptop:** Stephen QA/UATs the USB experience on a spare laptop — the
  real "non-technical first-time user" signal for this slice.

## Backlog (stub)

- **Raspberry Pi (arm64) — next after amd64.** Not an ISO: a pre-installed
  `.img` flashed via Raspberry Pi Imager, reusing Ubuntu's existing Pi image
  tooling (`arm64+raspi`). The twin/gateway/watcher are architecture-neutral
  (Rust/Go); the work is the arm64 image + the AT-SPI live path on Pi.

## Open questions

1. **Configurator stack:** GTK4 vs localhost web UI (reuse the gateway's
   HTTP face). Recommend the web UI — least new dependency, and the gateway
   already has a localhost pattern.
2. **"PinDrive Linux"** — confirm this means the bootable-USB-pen-drive
   path (the hybrid ISO's `dd` route). If it names something more specific,
   fold it in.
3. **curtin reuse vs a minimal custom partitioner** — recommend curtin
   (mature, Btrfs-aware, already ships in the Ubuntu installer).
