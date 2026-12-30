# Services in the installed system (wi-albireo-13)

How the three M1 services — `twin-service`, `gateway`, `watcher` — are
built, packaged into the installer ISO, installed onto the target, and
started. This is the user guide for the service seeding; the build is
in `installer/build-services.sh` and the install step in
`installer/install-services.sh`.

## Build (build host)

`installer/build-services.sh` (also invoked by `installer/build-iso.sh`):

| Service | Build | Notes |
|---|---|---|
| `twin-service` | `cargo build --release --features live` | The **`live` zbus path** is the live AT-SPI source — a plain release build can only replay scripted desktops (`--sim`), which would fail the "live twin" gate. |
| `gateway` | `go build` | `models.json` is **`go:embed`-ed** — the default registry rides inside the binary. There is no separate registry file to install. |
| `watcher` | `go build` | stdlib only. |

Output: `$WORKDIR/stage/albireo-services.tar.gz` containing
`bin/{twin-service,gateway,watcher}`, `systemd/*.service` and
`default-config/gateway.env`. `build-iso.sh` maps that tarball (and
`install-services.sh`) onto the ISO at `/albireo/`.

## Install (subiquity late-commands, on the live system)

`installer/autoinstall.yaml` runs, after `systemctl enable ssh` and
**before the btrfs pivot**:

```sh
/cdrom/albireo/install-services.sh /cdrom/albireo/albireo-services.tar.gz /target
```

Bare late-command (not `curtin in-target`): the ISO's `/albireo` is
mounted on the **live** system at `/cdrom/albireo/`, and the chroot has
no `/cdrom` bind-mount — `in-target` looked for the tarball at
`/albireo/` inside the target and never found it (wi-albireo-13-fix).
The script installs into the `/target` root; `ROOT=/target` takes its
`systemctl --root=` enable branch (symlink-only — the units start on
first boot, not in the installer). The transport is plain `tar.gz`:
gzip is in the Ubuntu live-server base, the zstd CLI is not.

### Layout on the installed system

```
/usr/lib/albireo/
├── twin-service    Rust, --features live release binary
├── gateway         Go binary (embedded models.json; see below)
├── watcher         Go binary
└── albireo-configurator  Go binary (the thin client, wi-albireo-17)
/etc/systemd/system/{twin-service,gateway,watcher,albireo-configurator}.service
/etc/albireo/gateway.env          the API-key path (empty by default, 0640)
    → ALBIREO_OPENROUTER_API_KEY / ALBIREO_TOKEN_LIMIT /
      ALBIREO_GATEWAY_ALLOWED_UIDS (the first-boot LLM gate fills this in)
    — the SAME file the configurator's llm setup writes the token
      limit to (installer/client/llmsetup.go: gatewayEnvPath)
/var/lib/albireo/                    gateway token-countdown state
    ├── advice-list.json           the release's dated model-advice list,
    │                                read through modeladvice.Load (ONE read
    │                                path: llmsetup.go AdviceListPath), which
    │                                verifies it against the manifest beside it
    │                                AND the digest compiled into the client
    └── advice-list.sha256         the integrity manifest beside it (its
                                     second field is advice-list.json — the
                                     names must match, so nothing renames it)
/run/albireo/                       runtime sockets (systemd RuntimeDirectory)
```

### Units

| Unit | Starts | Runs as | Wanted by |
|---|---|---|---|
| `twin-service` | `/usr/lib/albireo/twin-service --live --stream` | `albireo` | `graphical-session.target` (so a desktop session exists) |
| `gateway` | `/usr/lib/albireo/gateway` (env from `/etc/albireo/gateway.env`) | `root` (the key holder, hardened: `ProtectSystem=strict`, `NoNewPrivileges=yes`, `PrivateTmp=yes`) | `multi-user.target` |
| `watcher` | `/usr/lib/albireo/watcher` | `albireo` | `graphical-session.target` |
| `albireo-configurator` | `/usr/lib/albireo/albireo-configurator -listen 127.0.0.1:8077` (client defaults) | `root` | `multi-user.target`, `After=gateway.service` |

- **`twin-service` and `watcher` are unused on a server install**
  (wi-albireo-19): both are gated on `graphical-session.target`, and a
  server install has no graphical session, so they never start (enabling
  a unit with `systemctl --root=` only symlinks it). The `albireo` they
  run as is a **placeholder**: it was the account the autoinstall used to
  bake in, and that account is gone (`interactive-sections: [identity]` —
  the person's own user is created during install now, under whatever
  name they choose). M3 converts both units to **per-user** units owned
  by the logged-in user: they have to run inside that person's desktop
  session, so a dedicated system user is not the right owner. The units
  themselves are unchanged here.

- **configurator:** serves the 7-step flow on loopback (`/api/health`,
  `/api/state`, `/api/firstboot/`). **No graphical-session gate, by
  design**: on a server install there is no provd socket and no
  graphical session, and the `llm`/`verify`/`finish` steps need only
  the gateway socket + loopback HTTP. It runs until first boot
  completes; `finish` refuses with "no LLM has passed verification"
  until `verify` reports pass.

- **twin:** `ProtectSystem=strict`, `ProtectHome=read-only` — no network
  (there is no LLM or cloud key anywhere near the twin; a real desktop
  session is required or it exits non-zero — it never degrades to a
  simulated twin).
- **gateway:** only the daemon that holds the LLM key; refuses to start
  unless `provider.only`, `data_collection=deny` and `zdr` are all set
  in its (embedded) registry — the privacy pin is structural, not
  advisory. An empty env file is a working default: local models serve,
  a cloud request is refused with a clear message.
- **watcher:** unprivileged; sockets live in `/run/albireo` and the only
  outbound connection the daemon ever opens is to the local Hermes
  adapter (a wake packet is pure data — no command exists in the wire
  format). It never reads hidden windows and saves only wake events.

## Gateway default config (the key path)

The fresh install ships a working default:

1. **Registry** — embedded in the binary at build time (`go:embed
   models.json`): stable aliases (`quick-cloud`, `local-small`, …)
   resolve to verified model+provider pairs whose privacy expectations
   are attested; `ALBIREO_MODEL_REGISTRY` can point elsewhere.
2. **Key** — the unit loads `/etc/albireo/gateway.env` (always present
   after install, 0640 root, empty by default). It must not contain a
   key until the first-boot LLM setup collects one — the M5 exit test
   (the LLM verification gate) is what fills it in. Until then the
   gateway starts fine and only refuses cloud requests.
3. **Limits** — `ALBIREO_TOKEN_LIMIT` unset means no cloud budget
   configured; same refusal posture.

## SBOM

No new dependencies (per AGENTS.md). Reused upstream pieces, recorded
in `docs/sbom.md`: Ubuntu 26.04 base ISO + subiquity/curtin (the
install backend, driven as-is), xorriso + isohybrid MBR (build-iso),
zbus (the twin's live AT-SPI path — already an M1 dependency of the
twin crate, no new crate added by this change).

## Verification (this change)

- `installer/build-services.sh` builds all three binaries and stages
  the tarball (`file` confirms ELF x86-64; tarball contents listed
  in its output).
- `installer/install-services.sh` rehearsed against a scratch target
  root: binaries land in `/usr/lib/albireo/` (0755), units in
  `/etc/systemd/system/` with `systemctl enable` symlinks under the
  right `.wants/` dirs, `/etc/albireo/gateway.env` at 0640, state and
  runtime dirs created.
- Runtime smoke on the authoring host: `watcher` comes up (socket +
  log line), `twin-service --sim` replays the spec stream, and
  `gateway --check` reports **configuration is valid** with
  `quick-cloud` privacy-attested (socket/state paths overridden for
  the unprivileged rehearsal only).

Full boot verification — `twin-service --live` against a real desktop,
the three units started by systemd, the LL gateway serving the
verification gate — is gate 3 on the installed system and is verified
on Proxmox by Hephaestus (this build host has no DMZ-adjacent
desktop session to boot into).
