# AGENTS.md

Context for AI agents working in this repository.

This is BuildWarden's driver registry (`buildwarden/buildwarden-registry`):
the entries of released driver builds, and `cmd/registry`, which checks and
compiles them. Its design, and the standards it follows until it has its own,
live in [`buildwarden/buildwarden`](https://github.com/buildwarden/buildwarden):

- the design: `docs/design/driver-registry.md`;
- the standards: `docs/development/README.md`.

## Where things are

| You need | Read |
|---|---|
| An entry's fields and this registry's rules | [`README.md`](README.md) |
| The checks and the compiler | [`cmd/registry/`](cmd/registry/) |
| The suite of the registry's format, and its pin | [`conformance/`](conformance/) |
| What CI runs on a submission | [`.github/workflows/ci.yml`](.github/workflows/ci.yml) |
| What publishes the registry | [`.github/workflows/publish.yml`](.github/workflows/publish.yml) |

## Working here

- Before pushing: `make test`, `make check` and `make conformance`.
- An entry is immutable: never edit or delete one under `drivers/`, except to
  add `yanked`. A fix is a new version.
- An entry is made from a driver's `describe`, by that driver's release, and
  `registry add` copies it here. Do not write one by hand.
- BuildWarden is a reference implementation (GLOBAL-12): nothing here makes
  this registry a trust root, or treats another registry as second-class.
- Never push `main`, force-push, or delete a remote branch (FLOW-16, FLOW-17).
- Agent sessions are recorded only to `buildwarden/buildwarden-sessions`
  (FLOW-18): `.entire/settings.json` names it, and the `sessions-private`
  check enforces it.
