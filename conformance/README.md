# The conformance hook

The registry's format is a seam specification of
[buildwarden/buildwarden-specs](https://github.com/buildwarden/buildwarden-specs),
which ships a black-box suite for it. `driver-registry/go.mod` pins the suite
at a release, `driver-registry/v0.1.0-dev.2`, in a module of its own, so that
the registry's module has no dependency. It never names a commit and has no
`replace` line.

| Target | What | Run by |
|---|---|---|
| `targets/compiled.toml` | the compiled files, in `dist/` | `make conformance`: on every pull request, and before every deployment |
| `targets/published.toml` | the published registry, at its address | the publish workflow, after a deployment |

Moving the pin changes what the registry is held to, so it is a design
decision, not a dependency bump. Write `go.mod` from nothing at the new release
and run `go mod tidy` in its directory.
