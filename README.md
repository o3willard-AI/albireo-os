# Albireo OS

An open-source, Ubuntu-based operating system in which a person and an AI collaborator share one live desktop and work through conversation.

**Status:** Milestone 1 ("twin proof") — building the digital twin first, the riskiest part of the MVP.

## What it is

Albireo OS pairs a person with an AI that already sees their screen — as structured text, via a live "digital twin" (no screenshots). Voice-first, MIT-licensed, built for everyday computer users.

The full vision, scope and rules live in two specifications. The product spec wins if they disagree:

- [Product specification](docs/product-specification.md) — vision, principles, MVP scope, milestones, acceptance criteria.
- [Technical specification](docs/technical-specification.md) — the Twin DSL, security model, service contracts, action catalog, test kit.

## Repository layout

```
services/    — the services built from scratch (Rust + Go)
  twin/      — Twin service: live screen text in the Twin DSL (Rust)
  gateway/   — LLM gateway: OpenRouter client + token counting (Go)
  watcher/   — prototype watcher: fixed rules + events (Go)
adapters/    — app adapters that feed the twin
  browser/   — browser page structure
  terminal/  — terminal contents
hermes/      — the Hermes adapter (read-only in M1)
docs/        — specifications + planning
tests/       — saved-screen corpus + contract tests
```

## Milestone 1

The current scope is **Milestone 1: the twin proof**. The claim it proves: a non-technical person can do real work by talking to a collaborator that already sees their screen.

The current task list lives in [docs/planning/milestone-1-tasks.md](docs/planning/milestone-1-tasks.md).

The primary test environment is a standard Ubuntu 26.04 LTS + GNOME virtual machine (8 GB) with a cloud LLM through OpenRouter.

## License

MIT. See [LICENSE](LICENSE).
