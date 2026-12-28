# The LLM gateway

Every model call in Albireo OS goes through this service. It is the only
process that holds the LLM key, the only place an alias becomes a model, and the
only thing that knows how many tokens are left.

It sits on the Hermes side of the service list in
`docs/technical-specification.md`: Hermes asks it for a model, it answers, and it
never handles mail, files or the desktop.

## What it does

- **Pins the privacy route.** Every cloud request goes out with the five
  settings section 5 requires, built from a registry entry rather than from the
  caller: `only` (the one verified provider), `allow_fallbacks: false`,
  `require_parameters: true`, `data_collection: "deny"`, `zdr: true`. There is no
  flag, no environment variable and no request field that produces a weaker set.
- **Maps a stable alias to a verified pair.** The installer and the desktop show
  the alias; the registry decides the model and the provider. An unknown alias is
  refused, never approximated, and a cloud entry that is not fully attested stops
  the gateway from starting at all.
- **Counts tokens for every request, local and cloud.** Input plus output, from
  the provider's own figures. A local model that reports no usage is marked
  `estimated` rather than passed off as exact.
- **Holds the two taskbar counters.** Session tokens (memory, resets when the
  service restarts) and tokens left (the user's limit minus cloud spend,
  persisted, and only the user resets it).
- **Reserves before it sends.** A cloud request reserves its maximum possible
  size — a pessimistic prompt estimate plus the whole allowed reply — so one
  large request cannot overshoot the limit. At 20% left the counter reports
  `warning: true` so the desktop can warn. At zero, work the AI started itself is
  refused with a pause; the user's own request is refused with
  `requires_confirmation: true` so the desktop asks.
- **Spends no cloud budget on local work.** A local exchange counts toward the
  session counter and moves the countdown not at all.

## Configuration

| Variable | Meaning |
| --- | --- |
| `ALBIREO_OPENROUTER_API_KEY` | The LLM key. Read in `config.go` and nowhere else; no log line, error or response carries it. |
| `ALBIREO_TOKEN_LIMIT` | The user's total cloud token limit, from the installer. A positive whole number. Without it, cloud aliases are refused and local ones still work. |
| `ALBIREO_GATEWAY_SOCKET` | Where to create the socket. Default `/run/albireo/gateway.sock`. |
| `ALBIREO_GATEWAY_STATE` | Where the countdown is kept. Default `/var/lib/albireo/gateway-state.json`, mode `0600`. |
| `ALBIREO_OPENROUTER_URL` | Overridden only by tests and by a mirror. Default `https://openrouter.ai/api/v1`. |
| `ALBIREO_GATEWAY_ALLOWED_UIDS` | Comma-separated accounts allowed to use the socket. Default: the account the gateway runs as. |

Flags `-socket`, `-state` and `-check` override the paths; `-check` validates the
configuration and exits without listening.

The socket is created mode `0660` — the desktop is expected to be in the
gateway's group — and each connection is checked against the allowed accounts by
the kernel's peer credentials, not by anything the caller sends.

The state file is part of the protected core. The gateway refuses to start if it
is group- or world-readable, if it belongs to another account, if it is not a
regular file, or if it carries a `limit` field of its own: the limit belongs to
the installer, and a stale file must not be able to raise it.

## The wire contract

One JSON request per line, one JSON answer per line, schema 1. A connection may
carry as many requests as it likes.

```json
{"schema":1,"request":"llm-3","chat":"chat-7","alias":"quick-cloud",
 "origin":"user","system":"You are the twin.","max_output_tokens":512,
 "messages":[{"role":"user","content":"What is on my screen?"}]}
```

```json
{"schema":1,"request":"llm-3","status":"ok","text":"...",
 "model":"openai/gpt-4o-mini","provider":"OpenAI","alias":"quick-cloud",
 "usage":{"prompt_tokens":412,"completion_tokens":38,"total_tokens":450,"source":"provider"},
 "cost_usd":0.0000846,
 "counters":{"session_tokens":450,"tokens_left":99550,"limit":100000,
             "limit_set":true,"cloud_tokens_used":450,"warning":false}}
```

A refusal carries `"status":"denied"` and one of these codes: `bad_request`,
`unknown_alias`, `no_api_key`, `limit_not_set`, `limit_reached`,
`privacy_unavailable`, `provider_error`, `peer_refused`. Every answer, including
a refusal, carries the counters so the taskbar stays truthful.

Unknown fields in a request are refused. That is the point: a caller cannot send
its own `provider` block, its own model name or its own base URL, because the
request type has no such field and anything unrecognised is an error rather than
a default. There is no streaming form yet; a request is answered in full.

## The registry

`models.json` is embedded in the binary and read-only, so neither the installer
nor the AI can add a route at run time. Each entry is an alias, the model, the
provider, the limits, and — for a cloud entry — a privacy attestation with the
date it was taken and how it was checked. A cloud entry without
`data_collection: "deny"`, `zdr: true` and a pinned `only` does not load.

Two aliases ship today: `quick-cloud` (`openai/gpt-4o-mini` via OpenAI, attested
by a live request on 2026-12-28) and `local-small` (a local OpenAI-compatible
server on this machine, no key involved).

The `quality` block is where the section 5 model verification goes (tool calling,
twin Q&A, planted instructions, first-token time, context). It is **not yet
filled for `quick-cloud`**: that verification is its own task, and the gateway
reports the gap in its startup log rather than implying a check nobody ran.

## Tests

```sh
cd services/gateway
go build ./... && go test ./...
```

The suite drives the real socket in a temporary directory, a real HTTP provider
stand-in, and the real request path — there is no second copy of the code under
test. It also checks the two things that would be quiet and expensive if they
went wrong: that no key-like string is committed anywhere in the repository and
that the key never appears in a response or a log line.

One check needs the outside world, and only runs when asked:

```sh
ALBIREO_LIVE_TEST=1 ALBIREO_OPENROUTER_API_KEY=... go test -run Live -v ./...
```

It makes one real request with the team's QA key, asks the provider directly for
its own usage figures for the same prompt, and fails if the gateway's count
disagrees with them.
