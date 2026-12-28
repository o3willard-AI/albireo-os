# App adapters (wi-albireo-04)

The two M1 adapters that turn "meaning the compositor cannot see" into
Twin DSL nodes: the **browser adapter** (Chrome DevTools Protocol) and
the **terminal adapter** (pty + terminal emulator). They speak the twin
service's §3 merge slot and never invent roles — only the Twin DSL
vocabulary (§2) is emitted.

## The contract (§3, screen change)

One NDJSON line per message, over a local Unix socket:

```json
{"schema": 1, "type": "adapter_content", "window": "w2",
 "source": "adapter", "trust": "untrusted",
 "twin": "page q1 src=adapter\n  term r1 \"hello\" trust=untrusted\n"}
```

- `schema` — the twin service rejects any other version.
- `type` — `adapter_content` (this contract covers adapter content only
  in M1; windows themselves come from the compositor layer).
- `window` — the window ID this adapter owns; the service attaches the
  content to that window record.
- `source`, `trust` — always `adapter` and `untrusted` for page/program
  content; the twin inherits trust downward.
- `twin` — a Twin DSL **fragment**: node lines only, no header. The
  service parses it with its own strict parser, so an adapter can never
  smuggle in an unknown role, a bad ID, or a masked field with a value.

Unknown fields are rejected (AGENTS.md: refuse unknown fields in
requests). A refused message kills nothing: the refusal is logged and
the connection continues.

## Running

Start the twin service's merge slot (pre-register the windows the
compositor would know about):

```sh
cargo build -p twin
services/twin/target/debug/twin-service --receive /tmp/twin.sock \
    --window=w1:browser:Flights\ to\ Lisbon \
    --window=w2:terminal:Terminal
```

Terminal adapter — a real pty, rendered through a terminal emulator;
visible lines become `term` nodes, scrolled history is counted in
`more`, the cursor line is the focused input field, program output is
`trust=untrusted`:

```sh
python3 terminal_adapter.py --socket /tmp/twin.sock --window w2 \
    --command "/bin/bash -c 'seq 1 40'" --rows 10
```

Browser adapter — a real Chromium over CDP; the page becomes
headings/text/links/buttons/fields/checks/choices/lists/tables/cells/
images, and canvas, video, SVG and iframes become `opaque` with a
`reason`. Passwords are `masked` and never carry a value:

```sh
chromium --headless=new --remote-debugging-port=9777 page.html &
python3 browser_adapter.py --cdp http://127.0.0.1:9777 \
    --socket /tmp/twin.sock --window w1
```

Both print their fragment to stdout when `--socket` is omitted.

## Dependencies

Runtime (`requirements.txt`):

- `pyte` — the terminal emulator: pty bytes → visible screen grid +
  scrolled-away history (the `more` attribute is its scrollback count).
- `websockets` — the CDP transport (the DevTools protocol is JSON-RPC
  over a websocket; the client itself is ~40 lines here).

Test-time: `pytest`, and a real Chromium fetched with
`playwright install chromium` (the CDP tests run against it; they skip
where no browser exists).

## Tests

`python3 -m pytest tests/` from this directory — 29 tests:

- `test_browser_mapping.py` — the DOM → DSL mapping on fixture trees:
  buttons are `button`, inputs are `field` with values, passwords are
  `masked` with no value, checkboxes are `check`, selects are `choice`,
  canvas/video are `opaque` with reasons, the page root is
  `trust=untrusted`, hostile text stays escaped data.
- `test_browser_cdp.py` — the same assertions against a **real
  Chromium** over real CDP on the fixture page.
- `test_terminal.py` — a **real pty**: visible lines become `term`
  nodes, 40 lines on a 10-row screen hide 31 in `more=31,0`, program
  output is `trust=untrusted`, the input field carries `focused`.
- `test_integration.py` — the full wire: `twin-service --receive` +
  both adapters delivering through the socket; the pushed stream carries
  both windows, a second adapter update arrives as an `@delta`, unknown
  JSON fields are refused.
