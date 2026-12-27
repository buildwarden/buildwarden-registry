# buildwarden-registry

BuildWarden's driver registry: one entry per released build of a driver, and
the tool that checks the entries and compiles them into the files `warden`
reads.

It is published at

```
https://buildwarden.github.io/buildwarden-registry/
```

The registry's format is the seam specification `driver-registry` in
[`buildwarden/buildwarden-specs`](https://github.com/buildwarden/buildwarden-specs),
whose suite holds the published files to it ([`conformance/`](conformance/)).
How `warden` selects and installs a driver from a registry is designed in
[Driver registry, selection and install](https://github.com/buildwarden/buildwarden/blob/main/docs/design/driver-registry.md).

This registry is a default source, not a root of trust. Any directory or URL
that holds the same files is a registry, and an operator's own is used as
this one is.

## Entries

An entry is one file:

```
drivers/<name>/<version>/<os>-<arch>.json
```

```json
{
  "name": "finch",
  "version": "0.2.0",
  "spec_version": [1],
  "host": "darwin/arm64",
  "guests": ["container:linux/arm64"],
  "external": {
    "executables": ["finch"],
    "instructions": "https://example.com/how-to-install-finch"
  },
  "location": "https://github.com/buildwarden/buildwarden-driver-container/releases/download/v0.2.0/warden-driver-container-darwin-arm64#sha256:<64 hex digits>"
}
```

| Field | Meaning |
|---|---|
| `name` | The driver's name: a lowercase letter, then up to 31 lowercase letters and digits |
| `version` | A semantic version, with no `v` and no build metadata |
| `spec_version` | The versions of the driver contract the driver speaks |
| `host` | The host platform the file is built for, `<os>/<arch>` |
| `guests` | The guests it runs on that host, each `vm:<os>/<arch>` or `container:<os>/<arch>` |
| `relay` | Optional: `forms`, the relay release forms it can launch, and `spec_version`, the versions of their specification it reads |
| `external` | Optional: what must be on the host that `warden` does not install. `executables` are programs on `PATH`, `services` are registered Windows services, `instructions` is an https URL that says how to get them |
| `location` | An https URL of the driver's executable itself, with its digest as the fragment |
| `yanked` | Optional: why this entry is withdrawn |

An entry is the driver's own statement (what its `describe` prints) plus
`location`, so a driver's release makes its entries from the built binaries.

## Rules of this registry

- An entry is in the file its content names. The file system is then what
  keeps a name, version and host to one entry.
- A `location` is an https URL with a `sha256` digest, and the file it names
  matches the digest. The format allows a path and no digest; this registry
  does not.
- An entry is immutable. It is never changed or removed; it may gain
  `yanked`. A fix is a new version.
- A field the format does not have is refused.

CI holds each of them on every pull request.

## Adding a release

A driver's release, a published GitHub release whose tag is `v` and the
driver's version, has its entries as files named
`registry-entry-<name>-<os>-<arch>.json`. In a clone of this repository, with
`git` and a `gh` that is logged in:

```console
$ go run ./cmd/registry add buildwarden/buildwarden-driver-qemu v1.0.0-dev.1
drivers/qemu/1.0.0-dev.1/darwin-arm64.json
drivers/qemu/1.0.0-dev.1/linux-amd64.json
opened https://github.com/buildwarden/buildwarden-registry/pull/7
```

It copies the entries byte for byte, checks them and the files they name, and
opens a pull request, which a maintainer merges. A release is added whole or
not at all: when an entry is refused, or is already here, nothing is pushed,
and the fix is a new release of the driver. It works in a temporary worktree,
so your checkout is not touched. `-base <branch>` adds to another branch than
the one that is published. It exits 0 when the pull request is open, 1 when
anything stopped it, and 2 when it is called wrongly; `go run` itself exits 1
for both failures.

## Withdrawing an entry

An entry stays in the registry for good, but `warden` does not choose one that
is withdrawn. In a pull request, add to the entry's file why:

```json
  "yanked": "boots no guest on QEMU 11"
```

and change nothing else in it.

## The compiled files

`make compile` writes what a client reads, under `dist/`:

```
dist/drivers.json           the names this registry has
dist/drivers/<name>.json    every entry of one driver, newest first
```

Each carries `"registry_version": 1`.

## Publishing

A merge to the publishing branch, `program/componentization`, publishes the
registry: [`publish.yml`](.github/workflows/publish.yml) compiles it, runs the
suite, deploys it to this repository's GitHub Pages site, waits until the
address serves the new files and runs the suite there. A file may be served as
it was for up to 10 minutes after a merge. The address itself has no page and
answers 404, as does every name the registry does not have.

A failed run is run again from its page. Only the branch's newest commit is
deployed, so running an old one again changes nothing on the site. The old run
may still fail: when only its last job, `served`, is run again, it waits 15
minutes for files that a newer commit has replaced.

When the componentization program lands, `main` becomes the publishing branch:

1. before the merge, let `main` deploy to the environment `github-pages`;
2. the change that lands the program names `main` in `publish.yml` and in
   `cmd/registry/add.go` (`publishingBranch`), and here;
3. after the merge, stop `program/componentization` from deploying there.

## Working here

```sh
make test         # vet and test the tool
make check        # check every entry
make compile      # check, then write dist/
make conformance  # compile, then run the driver-registry suite over dist/
```

`go run ./cmd/registry immutable -base origin/main` and `go run
./cmd/registry fetch <entry>...` are the two checks CI adds on a pull
request.

## License

Apache License 2.0; see [LICENSE](LICENSE).
