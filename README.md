# buildwarden-registry

BuildWarden's driver registry: one entry per released build of a driver, and
the tool that checks the entries and compiles them into the files `warden`
reads.

The registry's format, and how `warden` selects and installs a driver from
it, are designed in
[Driver registry, selection and install](https://github.com/buildwarden/buildwarden/blob/main/docs/design/driver-registry.md).
The format becomes the seam specification `driver-registry` in
[`buildwarden/buildwarden-specs`](https://github.com/buildwarden/buildwarden-specs);
until it is written, that design and `cmd/registry` are the reference.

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

## The compiled files

`make compile` writes what a client reads, under `dist/`:

```
dist/drivers.json           the names this registry has
dist/drivers/<name>.json    every entry of one driver, newest first
```

Each carries `"registry_version": 1`. Publishing them, and the URL `warden`
has as its default registry, are not set up yet.

## Working here

```sh
make test       # vet and test the tool
make check      # check every entry
make compile    # check, then write dist/
```

`go run ./cmd/registry immutable -base origin/main` and `go run
./cmd/registry fetch <entry>...` are the two checks CI adds on a pull
request.

## License

Apache License 2.0; see [LICENSE](LICENSE).
