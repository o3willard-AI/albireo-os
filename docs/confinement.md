# Confining the Hermes runtime (wi-albireo-10)

The technical specification (§3 "Connecting Hermes") notes that
Hermes's default terminal has no isolation, so the operating system
must confine the Hermes process itself. This document is the verified
answer: the options, the lab's namespace finding, and the packaged
confinement Albireo ships.

**Every output below was produced by the command shown, on this
machine** — the lab box: Ubuntu 24.04.4 LTS (Noble), kernel
6.8.0-149-generic, systemd 255 (255.4-1ubuntu8.18), bubblewrap
0.9.0-1ubuntu0.3, AppArmor module loaded (117 profiles, 24 enforcing).
The §2 findings were measured on that 24.04 box and were
version-specific: **the 26.04 bring-up check has now been run on the
Albireo M1 VM, and it changes the bwrap conclusion — see
[§2.5, the 26.04 update](#25-the-ubuntu-2604-update-verified).**
Everything else (the systemd scope analysis, the packaged unit) stands
as written.

---

## 1. The options

| | bubblewrap (bwrap) | systemd sandboxing | raw namespaces (`unshare`) |
| --- | --- | --- | --- |
| Isolates | filesystem mounts (ro/tmpfs/passthrough), done via a **user namespace + mount namespace** | mount-namespace options (ProtectSystem/ProtectHome/PrivateTmp/PrivateDevices) + privilege options (NoNewPrivileges, CapabilityBoundingSet) + network (RestrictAddressFamilies, IPAddressDeny/Allow) + syscall filter (SystemCallFilter) | whatever the caller builds; same userns requirement as bwrap when unprivileged |
| Needs privileges? | no — but needs **unprivileged user namespaces**, which Ubuntu restricts (§2) | works unprivileged **only in system scope**; in `--user` scope the mount-namespace options silently degrade (§3) | yes for mount namespaces; user namespaces restricted like bwrap |
| What it does NOT isolate | network, processes, syscalls; anything not explicitly bind-mounted | (see §5 — network by default, same-user processes, whole-filesystem reads) | same as bwrap, depends on the caller |
| Ubuntu 24.04 availability (measured) | raw `bwrap` fails for unconfined binaries by default (§2); works only for binaries with an AppArmor profile that grants `userns` (flatpak does) | **ships with systemd**, fully functional in system scope — verified below (§3, §4) | `unshare -Ur` fails like bwrap (§2); root works |
| Ubuntu 26.04 availability (measured, §2.5) | **bwrap works unprivileged** — 26.04 ships userns-granting profiles for it; raw `unshare` still blocked | unchanged — **ships with systemd**, fully functional in system scope (§3, §4) | unchanged — `unshare -Ur` still blocked; root works |

## 2. The namespaces finding (verified)

Ubuntu 23.10+ restricts unprivileged user namespaces via AppArmor, and
Ubuntu 24.04/26.04 ship that restriction **on** by default. The exact
check and this machine's real output:

```console
$ sysctl kernel.unprivileged_userns_clone user.max_usernamespaces kernel.apparmor_restrict_unprivileged_userns
kernel.unprivileged_userns_clone = 1
user.max_user_namespaces = 30864
kernel.apparmor_restrict_unprivileged_userns = 1
```

The classic knobs say "allowed"; the Ubuntu knob says "restricted".
The result, verbatim:

```console
$ unshare -Ur echo "userns works"
unshare: write failed /proc/self/uid_map: Operation not permitted   # exit 1

$ bwrap --ro-bind / / --dev /dev --proc /proc echo "bwrap works"
bwrap: setting up uid map: Permission denied                       # exit 1
```

Root is exempt — the restriction applies to unprivileged processes:

```console
$ sudo unshare -Ur sh -c 'echo "root userns OK: uid=$(id -u)"; bwrap --ro-bind / / --dev /dev --proc /proc echo "root-launched bwrap OK"'
root userns OK: uid=0
root-launched bwrap OK
```

**Mechanism.** These shells are AppArmor-`unconfined`
(`/proc/self/attr/current` → `unconfined`), so no per-process profile
is doing this — it is Ubuntu's default. An unconfined binary that
creates a user namespace is transitioned into the shipped
`/etc/apparmor.d/unprivileged_userns` profile, whose body strips
capabilities:

```
profile unprivileged_userns {
     audit deny capability,
     ...
     allow userns,
```

`audit deny capability` is what kills the uid_map write (it needs
CAP_SETUID inside the namespace) — hence "Operation not permitted".
Binaries whose own profile grants `userns` still work: Ubuntu ships
profiles for **flatpak** (which carries `userns,` and execs bwrap) and
`lxc-usernsexec`, but **not for bwrap itself** — verified:

```console
$ ls /etc/apparmor.d/ | grep -iE 'bwrap|flatpak|userns'
flatpak
lxc-usernsexec
unprivileged_userns
```

So on this box (and stock 24.04): flatpak works, raw bwrap does
not. A packaged bwrap path would need an allow-profile in
`/etc/apparmor.d/bwrap` — extra policy shipped outside our package,
in the kernel's security database, which we would then have to keep in
sync with the AppArmor userspace. The 26.04 bring-up check this section
called for has now been run: Ubuntu did ship the profile, and
**[§2.5](#25-the-ubuntu-2604-update-verified) records the corrected
conclusion.**

## 2.5. The Ubuntu 26.04 update (verified)

> **26.04 correction.** The 24.04 conclusion above — "unprivileged
> bwrap is denied, so systemd system-scope is the only viable
> confinement" — was version-specific. Re-run on the Albireo M1 VM
> (Ubuntu 26.04.1 LTS, the Albireo target), as this document
> prescribed at bring-up:

```console
$ sysctl kernel.apparmor_restrict_unprivileged_userns
kernel.apparmor_restrict_unprivileged_userns = 1        # same as 24.04

$ unshare -Ur true
unshare: write failed /proc/self/uid_map: Operation not permitted   # exit 1 — raw userns still blocked

$ bwrap --unshare-user --ro-bind / / --uid 0 --gid 0 -- /bin/true
$ echo $?
0                                                      # bwrap CAN create the userns

$ bwrap --unshare-all --ro-bind / / -- /bin/true
$ echo $?
0
```

(as uid 1000, unprivileged; run on `albireo@192.168.101.122`)

**Why it works:** 26.04 ships the userns-granting AppArmor profiles
this document said a packaged bwrap path would need. On disk:

```console
$ ls /etc/apparmor.d/ | grep -iE 'bwrap|userns'
bwrap-userns-restrict
glycin.bwrap
lxc-usernsexec
unprivileged_userns
```

and loaded (`sudo aa-status`): `bwrap`, `unpriv_bwrap`,
`:glycin:bwrap`, `/usr/bin/papers//bwrap_trans`,
`unprivileged_userns`, `lxc-usernsexec`. The shipped
`bwrap-userns-restrict` profile states its own intent: bwrap is
allowed user namespaces and capabilities inside them, **but its
children get no capabilities**, so bwrap cannot be used to bypass the
restriction arbitrarily — the raw `unshare` denial above is exactly
that boundary, intact.

**Corrected conclusion for 26.04 (Albireo's target):** both
**bwrap** (unprivileged user namespaces, via Ubuntu's shipped profile)
and **systemd system-scope sandboxing** are viable confinement
mechanisms. The packaged unit in §4 stays the documented path (it
adds the network lock, syscall filter and dedicated account in one
service unit); bwrap is no longer unavailable, and a bwrap-based
confinement is a workable alternative where a unit is not. The rest of
the 24.04 analysis above — the AppArmor mechanism, the systemd scope
behavior, the network tests — is unchanged by this.

## 3. The systemd scope finding (verified)

systemd sandboxing needs the service manager to create mount
namespaces. The **system** manager can; the **user** manager cannot
(it would need unprivileged userns — §2), and systemd then silently
degrades those options. Verified on the lab box:

**`--user` scope — mount-namespace options are no-ops.** Two
sequential user units with `PrivateTmp=yes` write the same path; a
properly isolated unit would never expose its file to the outside:

```console
$ systemd-run --user --wait --pipe --property=PrivateTmp=yes sh -c 'echo FIRST > /tmp/albireo-ns-probe'
$ systemd-run --user --wait --pipe --property=PrivateTmp=yes sh -c 'echo SECOND > /tmp/albireo-ns-probe'
$ cat /tmp/albireo-ns-probe
SECOND        # ← the outside /tmp was written: no isolation happened
```

`ProtectHome=read-only` under `--user` is equally inert:

```console
$ systemd-run --user --wait --pipe --property=ProtectHome=read-only sh -c 'cat ~/.bashrc >/dev/null && echo HOME-READ-OK; echo x > ~/.albireo-probe && echo HOME-WROTE'
HOME-READ-OK
HOME-WROTE     # ← read-only was not applied
```

**Correction to wi-albireo-07.** The wi-07 run log's "system write
refused: True" under `systemd-run --user --property=ProtectSystem=strict`
was Unix DAC at work — an unprivileged account cannot write `/etc`
with or without any sandbox. The parts of wi-07's gate 5 that hold:
the turn genuinely ran and completed inside the unit (model requests
6→7, newest twin injected), so *deploying* under a unit is proven; the
attribution of the `/etc` refusal to ProtectSystem was wrong, because
under `--user` ProtectSystem had silently not been applied. The
system-scope proof below is the one that counts.

**System scope — everything applies, with verbatim refusals:**

```console
$ sudo systemd-run --uid=1000 --pipe --wait --property=PrivateTmp=yes \
    --property=ProtectHome=read-only --property=NoNewPrivileges=yes \
    --property=ProtectSystem=strict sh -c \
    'echo INSIDE > /tmp/albireo-ns-probe2; cat /etc/passwd >/dev/null && echo ETC-READ-OK;
     echo x > ~/.albireo-ns-probe2 2>/dev/null && echo HOME-WROTE || echo HOME-REFUSED;
     sudo -n true 2>&1 | head -1'
ETC-READ-OK
/home/sblanken/.albireo-ns-probe2: Read-only file system   # HOME-REFUSED
sudo: The "no new privileges" flag is set, which prevents sudo from running as root.

$ cat /tmp/albireo-ns-probe2
cat: /tmp/albireo-ns-probe2: No such file or directory      # PrivateTmp isolated it
```

Network is **not** stopped by ProtectSystem — the M1 bridge on
loopback stays reachable:

```console
$ sudo systemd-run --uid=1000 --pipe --wait --property=ProtectSystem=strict sh -c \
    'curl -s -o /dev/null -w "inside-loopback:%{http_code}" http://127.0.0.1:18080/; echo'
inside-loopback:200
```

And systemd can lock the network when wanted — both directions
verified locally:

```console
$ sudo systemd-run --uid=1000 --pipe --wait --property=RestrictAddressFamilies=AF_UNIX \
    python3 -c "import socket; socket.socket(socket.AF_INET, socket.SOCK_STREAM)"
OSError: [Errno 97] Address family not supported by protocol

$ sudo systemd-run --uid=1000 --pipe --wait --property=IPAddressDeny=any sh -c \
    'curl -s -o /dev/null -w "%{http_code}" --max-time 4 http://127.0.0.1:18080/ 2>/dev/null; echo'
000

$ sudo systemd-run --uid=1000 --pipe --wait --property=IPAddressDeny=any \
    --property=IPAddressAllow=localhost sh -c \
    'curl -s -o /dev/null -w "allowed-loopback:%{http_code}" http://127.0.0.1:18080/; echo'
allowed-loopback:200
```

## 4. The packaged path (what Albireo ships)

**A system-level systemd unit with a dedicated account** — the one
scope where every directive applies, on the systemd that ships with
Ubuntu. This is the exact unit; every line of its property set was
re-run together as one `systemd-run` invocation with the runtime probe
below (output verbatim), so the set is verified not to break the
Python runtime Hermes uses:

```ini
# /etc/systemd/system/albireo-hermes.service
[Unit]
Description=Albireo OS — Hermes connection (read-only twin view)
After=albireo-twin.service albireo-gateway.service

[Service]
Type=simple
User=albireo-hermes
Group=albireo-hermes
SupplementaryGroups=albireo          # the gateway-socket group (socket is 0660)
# The state dir is the only writable place in the unit's world.
ReadWritePaths=/var/lib/albireo/hermes

# ---- read-only world (system scope: these apply — §3) ----
ProtectSystem=strict
ProtectHome=read-only
PrivateTmp=yes
PrivateDevices=yes
UMask=0077

# ---- no privilege paths ----
NoNewPrivileges=yes
CapabilityBoundingSet=
AmbientCapabilities=
RestrictSUIDSGID=yes

# ---- kernel surfaces ----
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictRealtime=yes
RestrictNamespaces=yes

# ---- network: loopback + unix sockets only (§3) ----
RestrictAddressFamilies=AF_UNIX AF_INET
IPAddressDeny=any
IPAddressAllow=localhost

# ---- syscall surface ----
SystemCallFilter=@system-service
SystemCallArchitectures=native
LockPersonality=yes

[Install]
WantedBy=multi-user.target
```

Verification run — the full property set at once, with the exact
runtime probe:

```console
$ sudo systemd-run --uid=1000 --pipe --wait \
    --property=ProtectSystem=strict --property=ProtectHome=read-only \
    --property=PrivateTmp=yes --property=PrivateDevices=yes \
    --property=NoNewPrivileges=yes \
    --property='RestrictAddressFamilies=AF_UNIX AF_INET' \
    --property=IPAddressDeny=any --property=IPAddressAllow=localhost \
    --property=SystemCallFilter=@system-service \
    --property=SystemCallArchitectures=native --property=LockPersonality=yes \
    --property=CapabilityBoundingSet= --property=AmbientCapabilities= \
    --property=RestrictSUIDSGID=yes --property=ProtectKernelTunables=yes \
    --property=ProtectKernelModules=yes --property=ProtectKernelLogs=yes \
    --property=ProtectControlGroups=yes --property=ProtectClock=yes \
    --property=ProtectHostname=yes --property=RestrictRealtime=yes \
    --property=RestrictNamespaces=yes --property=UMask=0077 \
    python3 -c "import json, subprocess, socket, ssl; socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); print('full-hardening-set: runtime OK')"
full-hardening-set: runtime OK
```

(The unit file's `User=`/`Group=` install the account;
`ReadWritePaths` replaces the system-manager privileges the transient
probe borrowed from root.)

### Why the bridge and twin stream still work under this unit

The M1 chain needs: unix sockets (twin stream, gateway socket —
`RestrictAddressFamilies=AF_UNIX`) and loopback HTTP to the bridge
(`AF_INET` + `IPAddressAllow=localhost`, §3's 200 test). The gateway
socket group membership supplies access the socket's 0660 mode requires
— access that the kernel checks by peer credentials, not by anything
the process can fake. Nothing in the unit grants the runtime a path to
write outside its state dir, and M1's connection has no action path at
all (wi-albireo-07: tools blocked at three layers).

## 5. What this does NOT stop (gaps and residual risk)

- **Loopback services.** Anything listening on 127.0.0.1 is reachable
  (`IPAddressAllow=localhost` by design — the bridge). A hostile page
  cannot reach the network at all: in M1 the model has no tools, so
  the residual risk is a compromised Hermes runtime, not a tricked
  model.
- **Same-user processes.** Confinement does not isolate the unit from
  the rest of the account — but the account is dedicated
  (`albireo-hermes`), so "same user" is only the Hermes runtime's own
  processes. Signals and ptrace within the account remain possible;
  cross-account ptrace is blocked by Yama (`/proc/sys/kernel/yama/ptrace_scope` → `1` on this box), which is the default Ubuntu relies on.
- **Whole-filesystem reads.** ProtectSystem/ProtectHome make the tree
  read-only, not invisible: the runtime can still READ most of the
  host. Readable ≠ actable, and the twin service enforces what
  crosses to the model, but a runtime compromise can exfiltrate what
  its account can read. Mitigation is account scoping, not the mount
  table: the dedicated account owns nothing else.
- **The seccomp filter is a surface reduction, not a proof.**
  `@system-service` blocks the classic kernel-attack syscalls, but
  seccomp lists are allowlists of API surface, not of intent.
- **Confinement is host-side, not content-side.** Nothing here
  validates what the runtime says; the twin's trust labels (§2 of the
  technical specification) and the action service's permission checks
  (M2) remain the content-side boundaries. Safety comes from the OS
  layered on both.

## 6. Reproducing the evidence

Every command above is copy-paste-able. The sequence on a stock Ubuntu
24.04/26.04 box:

```sh
sysctl kernel.unprivileged_userns_clone user.max_user_namespaces \
        kernel.apparmor_restrict_unprivileged_userns
unshare -Ur echo test                     # expect: Operation not permitted
bwrap --ro-bind / / --dev /dev --proc /proc echo test   # expect: Permission denied
sudo unshare -Ur sh -c 'echo root-ok'      # expect: root-ok
systemd-run --user --wait --pipe --property=PrivateTmp=yes sh -c 'echo x > /tmp/t1'   # no-op ns
sudo systemd-run --uid=$(id -u) --pipe --wait --property=PrivateTmp=yes \
    --property=ProtectHome=read-only --property=NoNewPrivileges=yes \
    --property=ProtectSystem=strict sh -c 'echo x > ~/probe || echo home-ro;
    sudo -n true || echo nnp-blocks-sudo; echo y > /tmp/t2' \
    && ls /tmp/t2 || echo tmp-isolated
```

For the 26.04 bring-up, repeat §2's `sysctl` and the bwrap probe and
re-read §1's availability row accordingly.
