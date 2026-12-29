# The install client (wi-albireo-14)

The thin client the Milestone-5 plan calls for: a localhost web UI that drives
the disk install through **subiquity's REST API** and the first-boot stage
through **provd**, with no Flutter and no fork of either backend
(`docs/planning/milestone-5-installer.md`, T3).

    installer/client/          one Go module, one binary, no build step beyond `go build`
      main.go                  flags, wiring, startup checks
      subiquity.go             the installer's HTTP surface over /run/subiquity/socket
      install.go               the install stage: the steps, in the installer's order
      firstboot.go             the first-boot stage: provd, plus the steps that are "later"
      provd.go, protowire.go   provd's gRPC surface, with the messages hand-encoded
      crypt.go                 crypt(3) SHA-512 for the installer's crypted_password
      server.go                the client's own HTTP API and the page's guards
      web/                     the page: plain HTML, CSS and JS, embedded in the binary

Run it on the machine being installed (or on the live installer):

    installer/client/albireo-client
      -listen 127.0.0.1:8077                       # the page; loopback only, by design
      -subiquity-socket /run/subiquity/socket      # where the live installer listens
      -provd-socket /run/gdm3/home/gnome-initial-setup/desktop-provision/init.socket
      -check                                       # report both backends and exit

`-check` prints what it found and exits 0 when both sockets answer, 1 when
subiquity does not, 2 when the flags are wrong. The page is at
`http://127.0.0.1:8077/`; the port is bound on loopback only, and a run refuses
to start on any other address, because this client can erase a disk.

## The install stage: what it drives

Every request below was taken from subiquity's own API definition
(`subiquity/common/apidef.py`) and framing (`subiquity/common/api/server.py`,
`subiquity/common/api/client.py`), not from a summary of them. Two details of
that framing matter and are easy to get wrong:

- **A payload argument travels in the body; every other argument is a query
  argument, JSON-encoded.** `POST /meta/confirm?tty=%22%22` is right; sending
  `tty` in the body is not. `POST /meta/mark_configured?endpoint_names=["locale",…]`
  likewise. The client has one helper that JSON-encodes query values, so a
  boolean goes out as `true` and a string as `"en_GB.UTF-8"`.
- **The answer's status is a header, not the HTTP code.** Success carries
  `x-status: ok`; failures carry `x-status: error` with `x-error-type` and
  `x-error-msg`. The client reports the message (the installer's own words, e.g.
  the `AttributeError` below) rather than a generic failure.

| Step | Requests | Notes |
| --- | --- | --- |
| locale | `GET /locale`, `POST /locale` (body: the locale string) | `POST` payload is a bare JSON string |
| keyboard | `GET /keyboard`, `GET /keyboard/needs_toggle?layout_code=&variant_code=`, `POST /keyboard` (`KeyboardSetting`) | a layout needing a toggle key is refused rather than half-applied |
| network | `GET /network`, `POST /network` | the live installer's DHCP is what the step confirms |
| proxy | `GET /proxy`, `POST /proxy` (body: a bare JSON string, empty for none) | **not optional**: the installer's mirror step waits for this controller to be configured before it will elect anything |
| source | `GET /source`, `POST /source?source_id="ubuntu-server"&search_drivers=false` | the source has to be answered *before* storage: the installer only starts examining systems once the source is known (`storage.py`, `_maybe_start_systems_probe`) |
| storage | `GET /storage/v2?wait=false` (probe), `POST /storage/v2/reset`, `POST /storage` (curtin config), `GET /storage/v2?wait=true` | see below |
| identity | `GET /identity/validate_username?username=…`, `POST /identity` (`IdentityData`) | the page's password is hashed inside the client; the installer never sees the plaintext, and the client's log never contains it |
| ssh | `POST /ssh` (`SSHData`) | an optional authorized key in the form reaches the installer, so the machine is reachable afterwards |
| mirror | `POST /mirror` (null payload), `POST /mirror/check_mirror/start?cancel_ongoing=false`, `GET /mirror/check_mirror/progress` | the null payload asks the installer to elect and stage a mirror; the step waits for the check |
| confirm | `POST /meta/mark_configured?endpoint_names=[…]`, `POST /meta/client_variant?variant="server"`, `POST /meta/confirm?tty=""` | the answered endpoints, plus the three screens this client declines for the operator; it refuses to confirm while any step is unanswered |
| done | `GET /meta/status`, `POST /shutdown?mode="REBOOT"&immediate=false` | reboot is refused until the installer reports `DONE` |

Confirm is the step that is easy to get wrong in a way that only shows up
twenty minutes later. subiquity will not leave `WAITING` after curtin returns
until **every postinstall-stage controller** has been marked configured
(`models/subiquity.py`, `wait_postinstall`) - and the postinstall stage's list is
wider than the install stage's. A client that marks only the screens it shows
(`locale`, `keyboard`, `network`, `proxy`, `source`, `mirror`, `storage`,
`identity`, `ssh`) installs the system correctly and then sits in `WAITING`
forever: never `DONE`, never rebootable. The three screens this client answers by
not offering them - Ubuntu Pro, third-party drivers, extra snaps - have to be
marked too, which is what `declinedEndpoints` in `install.go` is.

Storage is the step with the most to say. The config it posts is the one in
`installer/autoinstall.yaml`, with **two** differences that matter.

The disk action carries **the id the installer's own probe reported** (`disk-vda`),
not a name of the client's choosing. A config that names the disk something new *renames* it
inside the installer's model, and every later lookup by the original id then
fails with `no such disk`. Submitting the step twice is treated as success when
the layout already matches (the client may have been restarted in between), and
`POST /storage/v2/reset` runs before a new config so the client's layout is the
only change to the disk.

The root partition's size is **an explicit byte count**, not the `-1` the
autoinstall uses for "the rest of the disk". subiquity does resolve a negative
size into the largest gap, but only on the autoinstall path
(`models/storage.py`, `apply_autoinstall_config`); a config **POSTed to
`/storage`** keeps the negative number and curtin hands it straight to sgdisk:

    partnum: 2 offset_sectors: 2099200 length_sectors: -1
    Running command ['sgdisk', '--new', '2:2099200:2099199', ...] -> exit code 4

which fails `block-meta` and takes the whole install down with it — the first
full run through this client died exactly there, with the installer in `ERROR`
and only the EFI partition on the disk. curtin starts the second partition one
mebibyte after the first ends, so the client sends the disk minus the EFI
partition, minus that alignment, minus a one-mebibyte tail. The shipped
`autoinstall.yaml` is unaffected: it is loaded through the autoinstall path,
where the `-1` is resolved. Anyone who later ports this config between the two
paths — or posts it to the API — has to do the arithmetic themselves.

The Btrfs `system`/`home` subvolumes of the product spec are **not** part of this
config. The shipped installer has no subvolume handler at all — the model logs
`ignoring unknown action type` and drops the actions (found in wi-albireo-12 and
recorded in `installer/findings`), so a config that names them would post
something the installer silently discards. The ISO's `autoinstall.yaml` reaches
the same layout through `late-commands`, which builds the subvolumes after
curtin's install and pivots the root; that remains the mechanism, and the
client's storage step is deliberately the layout the installer can actually
execute. Whoever next touches this should decide whether the pivot belongs in
the client's first-boot stage instead of the ISO.

## The first-boot stage: what it drives

provd's socket is a gRPC endpoint (`provd/internal/consts`, `provd/protos`).
The client drives:

| Step | Method |
| --- | --- |
| account | `/user.UserService/ValidateUsername`, `/user.UserService/CreateUser` |
| locale | `/locale.LocaleService/GetLocale`, `/locale.LocaleService/SetLocale` |
| timezone | `/timezone.TimezoneService/GetTimezone`, `/timezone.TimezoneService/SetTimezone` |

After setting the locale or the timezone it reads the value back and reports a
mismatch as a failure, so a "saved" that did not take is not reported as success.
The steps the product flow defers — the LLM setup, verification, speech,
listening and permissions — are rendered as `later` and refuse to advance; that
is the "7-step flow with deferred steps marked later" of the milestone plan, with
the backend-driven system setup (account, locale, timezone) ahead of them, which
is where provd's own first-boot does it.

**Dependency note (AGENTS.md: no new dependencies without a written reason).**
The client's Go module requires `google.golang.org/grpc` (Apache-2.0, recorded in
`docs/sbom.md`). provd's only interface is gRPC over a Unix socket; speaking it
without a dependency would mean implementing HTTP/2 framing and HPACK —
including its Huffman tables — by hand so that this client could re-implement
what Canonical's own client library already does, which is a worse trade for a
component whose correctness is the whole point. The messages themselves are
hand-encoded protobuf (about a hundred lines, with field numbers taken from
`provd/protos/*.proto`), so no code generation and no protobuf runtime is
involved. Everything else in the client is the standard library — including
`crypt(3)` SHA-512, which the installer's `IdentityData` requires and the Go
standard library does not provide.

## How it is verified

- `go test ./...` in `installer/client/`: 36 tests. Two stand-ins carry most of
  the weight: a stand-in subiquity (a second implementation of the installer's
  HTTP surface, including its `x-status` framing, its JSON query arguments, the
  `PROBING`-until-the-source-is-known behaviour of the storage probe, and the
  way a config renames a disk) and a stand-in provd (the three gRPC methods,
  registered under the real full method names). The SHA-512 in `crypt.go` is
  checked against vectors from `openssl passwd -6`, and the client's HTTP guards
  have their own tests.
- The page is driven in a real browser against a live installer: the steps were
  clicked and submitted through the embedded HTML/JS, and the installer's own log
  records the matching requests.
- A real install: `ubuntu-26.04.1-live-server-amd64.iso` booted under qemu/KVM on
  big-inference, with a CIDATA seed whose `early-commands` do nothing but start
  sshd with a key so the run can get in — every answer the installer received
  came from the client. The client ran inside the live session, and the install
  was driven through its HTTP API, which is exactly what the page calls.
- Seven defects that only a live installer could have produced, each now covered
  by a test: the page hung because its first state request waited on a probe that
  cannot finish before the source step; the storage config renamed the disk and
  broke its own later lookups; the "layout already matches" path skipped marking
  the step answered, so confirm refused with `storage has not been answered`
  while the disk held the right layout; the mirror step started a check against a
  mirror nothing had staged, which subiquity answers with
  `'NoneType' object has no attribute 'uri' (AttributeError)`; the mirror step
  ran without the proxy step, which left the installer's own election waiting on
  a controller that was never configured - a request that never returns rather
  than one that fails; and the client read the election's answer as `ok` when
  subiquity sends a Python enum by name, so a successful election (`OK`) was
  reported as "no usable mirror"; and the storage config carried the
  autoinstall's `size: -1` for the root partition, which the installer's model
  accepts and curtin cannot execute, killing the install at the partitioning
  stage.

## Open items

- **The account exists twice in this flow.** The install stage creates the
  account through subiquity's identity step (a server install needs a user), and
  provd's first-boot `CreateUser` is the desktop flow's account creation. On this
  ISO the operator would be asked for an account that already exists. The client
  pre-fills the provd form from what subiquity was told and shows the installer's
  verdict, but the integrator should decide which component owns the account.
- **provd is not on the live server ISO**, so the first-boot stage has not been
  driven against a real provd — only against the stand-in, which implements the
  methods and messages of the protos. Exercise it on a desktop image, or with
  provd built from `canonical/ubuntu-desktop-provision` on an installed system,
  before trusting the stage.
- **A cancelled request can abandon a step.** If the browser or the operator goes
  away in the middle of a step, the client's request is cancelled with it. The
  steps that change something are written to be re-runnable (storage resets and
  re-posts, the mirror re-elects), but a half-answered step is indistinguishable
  from an unanswered one in the page.
- **The installer's error state is terminal.** An unhandled error inside
  subiquity puts the whole install in `ERROR`; the client shows the state, but
  recovering means restarting the installer, not retrying the step.
- **No disk-layout review before confirm.** The page posts the config and reads
  it back, but it does not show the operator the resulting partitions. The
  installer's own partition editing is not exposed here at all.
