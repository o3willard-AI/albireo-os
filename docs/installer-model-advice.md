# The model-advice list (wi-albireo-16)

The installer assumes people know which model they want, and offers advice only
when asked. At the moment advice is asked for, no LLM is connected to give it,
so the advice has to ship with the OS: a dated list of candidate models with
quality, speed, price and privacy scores plus their verification state, and the
logic that turns a request into a three-candidate comparison.

Sources: `docs/planning/milestone-5-installer.md` (T6),
`docs/technical-specification.md` §"LLM verification",
`docs/product-specification.md` §"Installation and hardware".

## What ships

| Piece | Where | What it is |
| --- | --- | --- |
| `advice-list.json` | `installer/client/modeladvice/` | The list: 5 models, dated, in canonical byte form |
| `advice-list.sha256` | beside it | The list's digest in `sha256sum` format — verifiable with no Albireo tooling |
| `pin.go` | beside it | The same digest compiled into the client, so an edited list on an installed machine is refused |
| the package | `installer/client/modeladvice/` | Load/verify, selection, comparison, rendering (standard library only) |
| `cmd/advice` | `installer/client/modeladvice/cmd/advice/` | `list`, `digest`, `verify`, `compare`, `seed` — the maintainer and reviewer tool |

It lives in the client's module because the configurator is what asks for the
advice; nothing in the package touches the network, a disk device or a
subprocess.

## The list's format

`format` is `albireo-model-advice/1`; a build refuses any other value rather
than half-reading it. Unknown fields are refused too, so a mistyped field can
never be silently ignored.

```
format, list_version (YYYY.N.N), released (YYYY-MM-DD)
scores: min, max, higher_is_better, dimensions{quality,speed,price,privacy}.meaning
models[]: id, name, kind (local|cloud), provider, artifact, context_tokens,
          min_memory_mib (local), pricing (cloud), scores{}, verification{}, notes
provenance[]
```

A score is a 0–100 judgement with a **basis** that says where it came from:

| Basis | Means | Required |
| --- | --- | --- |
| `measured` | Albireo ran its own harness and the number is in the named result file | `value` + `source` (a committed path) |
| `quoted` | A provider's own quote, taken on a date | `value` + `source` (a URL) |
| `editorial` | The release's judgement | `value` (and a note explaining it) |
| `unknown` | No score is given | nothing — and **no `value`** |

An unknown score is not a low score: it is shown as `—`, it never wins a
dimension, and it never pushes a scored model down the ranking.

A model's verification state is one of:

| Status | Means | Shown to the user as |
| --- | --- | --- |
| `verified` | All five gate checks passed (the gate in the technical spec) | "passed the full verification gate (checked <date>)" |
| `measured` | Albireo's own judgement/QA harnesses have run against it; the gate has not | "measured on Albireo's own corpora (…), full gate not run yet — candidate, not verified" |
| `not-run` | Listed only (currently the cloud entries) | "not measured and not verified by this release" |
| `withdrawn` | Pulled from the list | "withdrawn from this list" |

The validation refuses a list that claims `verified` without the gate's five
checks recorded and passing, so the strongest word in the format cannot be used
loosely.

## How the numbers in the shipped list were made

Nothing in the list is a guess dressed up as a measurement:

- **Speed, the three local models — measured.**
  `services/watcher/model-comparison-results/*-watcher.json` (wi-albireo-09, runs
  of 2026-12-28 on big-inference, CPU-only, 40 threads). The score applies a
  stated band to the measured mean latency: `<500 ms → 95`, `<1000 → 80`,
  `<2000 → 65`, `<5000 → 45`, `<20000 → 25`, else `10`. So 415 ms → 95, 1344 ms
  → 65, 2994 ms → 45.
- **Price for the two cloud entries — quoted.** OpenRouter's public model list
  (`https://openrouter.ai/api/v1/models`), fetched 2026-12-29: Qwen3.8 27B is
  $0.06/$1.96 per million input/output tokens, Qwen3.8 Flash $0.15/$0.47. The
  band applied to the input price is `<0.05 → 100`, `≤0.10 → 85`, `≤0.25 → 70`,
  `≤0.50 → 55`, `≤1.00 → 40`, `≤2.00 → 25`, else `10`.
- **Quality — editorial**, informed by and citing the twin-QA runs: 3 of 3 twin
  questions answered correctly for the 14B and the 32B, 1 of 3 for the 3B, plus
  the watcher role's missed wake-ups. The 14B and the 32B are judged equal
  (quality is a tie between them, so the measured speed decides) — which is the
  same conclusion wi-albireo-09 reached for the twin's slot.
- **Price and privacy for the local models — editorial.** Local means no metered
  cost and nothing leaves the machine; the *real* cost is memory, which the list
  records as a measured peak.
- **`min_memory_mib` — measured, with a stated rule.** The peak RSS from both
  runs, rounded up to the next 1024 MiB, plus 2048 MiB for the desktop, twin and
  speech model: 3B → 6144, 14B → 18432, 32B → 36864. On a 16 GiB laptop only the
  3B fits, and the comparison says so instead of listing models that would not
  run.
- **Quality and speed for the cloud entries — unknown.** No Albireo measurement
  of a cloud model exists, and none is invented: the four models that *have*
  been measured are local ones.

**What the list does not claim:** no model in it has passed the full five-check
verification gate. That work is milestone-5 T5, and until it lands, advice is
offered in the honest `measured` form — the comparison prints the sentence
"this release's list has no model that has passed the full verification gate
yet" on the same screen as the scores.

## The canonical byte form, and why the digest is over bytes

The list is a file people read and review, so it is pretty-printed with sorted
keys; the digest is taken over **exactly those bytes**. That is what lets a
reviewer verify a list with `sha256sum`, in any language, with no Albireo code —
and it removes the two things that break cross-language digests (float
formatting and key order, both of which the format forbids by construction).

Canonical form v1:

- UTF-8, LF line endings, exactly one trailing newline;
- object keys sorted by UTF-8 byte order, at every level;
- two spaces per level, `": "` after a key, one array element per line;
- **integers only** — no floats, no exponents (prices are decimal *strings*, so a
  price never depends on a float formatter);
- minimal JSON escapes; non-ASCII stays raw UTF-8.

That is reproducible, without Albireo tooling, as:

```python
json.dumps(obj, sort_keys=True, indent=2, ensure_ascii=False) + "\n"
```

and verified end to end: the digest of the shipped list computed that way,
computed by `sha256sum`, and recorded in `advice-list.sha256` and in `pin.go`,
are all the same:

```
5ec7992de076114aae3c9aa7aa83fa2df9aa934028aa515fd214cce3e203ecbc
```

Anyone can check a list they were handed:

```sh
cd installer/client/modeladvice && sha256sum -c advice-list.sha256
```

## The trust chain, and what it does not cover

Three layers, each of which refuses rather than repairs:

1. **Canonical form.** A reformatted or hand-edited file is `ErrNotCanonical` —
   the digest is over bytes, so a reformat is a real difference.
2. **The manifest.** `advice-list.sha256` records the digest; `sha256sum -c`
   checks it with no Albireo code, and `installer/build-iso.sh` refuses to build
   an ISO whose list does not match the manifest that ships with it.
3. **The compiled-in pin.** The same digest is compiled into the client
   (`PinnedDigest`). Editing the list *and* the manifest on an installed machine
   is still caught, because the pin cannot be edited with them.

**What this is not.** The specs say the list is "signed". It is not: Albireo has
no signing key, and this slice did not invent one. What it has is an
*authenticated* hash chain — the release's own bytes, pinned in the binary and
verifiable by anyone. An attacker who can rewrite the whole release (list,
manifest and client binary together) is not caught by anything here; that is what
a signature, or the release channel's published checksum, is for. The migration
path is to sign `advice-list.sha256` with a release key (minisign/sigstore) and
keep the pin as the offline check; `VerifyDigests` is the single place that
would gain that check. Until then the honest description is the one above, and it
is the description this package's documentation uses.

## Using it

```sh
cd installer/client
go run ./modeladvice/cmd/advice verify  -list modeladvice/advice-list.json   # the trust chain
go run ./modeladvice/cmd/advice list    -list modeladvice/advice-list.json   # what the release knows
go run ./modeladvice/cmd/advice compare -list modeladvice/advice-list.json -memory-mib 65536
go run ./modeladvice/cmd/advice compare -list modeladvice/advice-list.json -kind cloud
go run ./modeladvice/cmd/advice compare -list modeladvice/advice-list.json -require verified
```

`compare` renders the table, the gaps and the caveats; add `-json` for the JSON
the configurator consumes. It exits 1 when nothing can be compared, after
printing why — the spec requires the failure to explain itself and hand the
person back to the previous step.

In Go:

```go
list, err := modeladvice.Load("/var/lib/albireo/advice-list.json") // verifies
cmp, err := modeladvice.Compare(list, modeladvice.Request{MemoryMiB: 8192})
cmp.Text()   // the page
cmp         // JSON-ready for the first-boot web UI
```

`modeladvice.Embedded()` is the same list compiled into the binary, checked
against the compiled-in manifest and pin; it is the fallback when the on-disk
copy is missing or has been tampered with.

**The first-boot consumer (wi-albireo-18):** the `llm` step
(`installer/client/llmsetup.go`, run by `firstboot.go`) is the step that offers
"name a model, or ask for advice". In advice mode it calls
`modeladvice.Load(AdviceListPath)` — `/var/lib/albireo/advice-list.json`, installed
by `installer/install-services.sh` beside its manifest — and maps each of the
list's models onto the small shape its comparison uses
(`{alias, note, price_note, privacy_note}`); the alias is the model's id, and the
notes are built from the list's own fields, so an unscored model says it is
unscored instead of rendering a 0.

The step verifies each candidate through the gateway and ranks the passers. A
candidate the gateway does not serve fails with the gateway's own
`unknown_alias` (the gateway resolves aliases from its own embedded registry,
`services/gateway/models.json`), which is recorded as a failed check with that
message rather than dropped — so with the registry this release ships, the
ranked failures are what the person sees until the chosen candidate is made
servable (`ALBIREO_MODEL_REGISTRY`, or the local server's model). That gap is
named in `docs/installer-llm-gate.md` rather than hidden by a mapping that would
have invented an alias the gateway never resolves.

The package's own `Compare` (selection, three candidates, gaps and caveats) is
still what a rendering consumer uses; the first-boot step builds its own small
list because the comparison page is not built yet. Neither path ever suggests a
model on its own: advice is produced only for an explicit request.

## Selection and comparison policy

Given a `Request` (kind, the machine's memory, how strict verification must be,
how many candidates):

1. **Eligibility.** Drop withdrawn models; drop models that do not meet the
   verification requirement (`measured` by default — `verified` is the strict
   setting the installer switches to when T5 lands); drop the other kind when a
   kind was asked for; drop local models whose measured memory floor is above the
   machine's memory. Nothing is dropped silently: each exclusion becomes a
   sentence in `Gaps`.
2. **Ranking.** Verification status first (verified before measured), then
   quality, speed, privacy and price — a scored model above an unscored one, then
   higher score first — and finally the id. That is a **total** order, so the same
   list always produces the same comparison, and `want` (3) cuts the list.
3. **Comparison.** One row per dimension with its meaning, the winner per
   dimension marked (a tie marks every model that reached the top score, and a
   dimension with fewer than two scores has no winner at all).
4. **Explanation.** `Gaps` says what the release could not offer, in words;
   `Caveats` labels every number on screen with its basis, generated from the
   data actually shown, so a measured score, a quote, an editorial judgement and
   a missing score can never be confused for one another.

## Maintaining the list

1. Edit the list's values (add models, change a measured score).
2. `go run ./modeladvice/cmd/advice seed -list modeladvice/advice-list.json` —
   canonicalises the file, rewrites `advice-list.sha256`, regenerates
   `pin.go`, and prints the digest. It decodes and validates *before* sealing, so
   a malformed list is never sealed.
3. `go test ./modeladvice/` — the suite asserts the shipped list is canonical,
   that its digest is still the one the Python recipe produces, that the pin
   matches, and that an edited list with a rewritten manifest is still refused.
4. `installer/build-iso.sh` verifies the list against its manifest before it
   packs the ISO, and the ISO carries both files at `/albireo/model-advice/`.

## Not verified

- **No gate-verified model exists yet** (milestone-5 T5); the strict mode refuses
  everything and says so.
- **No cloud model has been measured** by Albireo; the cloud entries carry quotes
  and an unpopulated quality/speed.
- **The comparison page has not been rendered in the configurator**: the
  first-boot `llm` step now READS and verifies the list
  (`installer/client/llmsetup.go`), but the web UI still shows the step's fields
  rather than the comparison table, so the rendering has been exercised through
  the CLI, the package's tests and the step's own tests only.
- **No real signature.** See "What this is not" above.
- **The list's install step has not run on a real install.** It is staged by
  `installer/build-services.sh` and installed to
  `/var/lib/albireo/advice-list.json` (with `advice-list.sha256` beside it) by
  `installer/install-services.sh`; that path was exercised against a real staged
  archive and a throwaway root, and the installed pair verifies with
  `sha256sum -c`, with the client's own reader, and with the renamed-file and
  edited-file negatives. It has not yet been through a full ISO install.
- `build-iso.sh`'s two new steps (verify before packing, extract-and-compare
  after) were exercised against a small synthetic ISO built with xorriso 1.5.6
  carrying the same `/albireo/model-advice/` layout, including the negative case
  (a tampered list fails both the digest check and the compare). The full 3 GB
  Ubuntu 26.04.1 image build has not been run for this slice, so the steps have
  not yet run inside it.
- The speed scores come from a CPU-only box under QEMU/44-core conditions; a GPU
  or a different quant can reorder the three local candidates.
