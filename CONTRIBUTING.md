# Contributing

You need Go 1.25 or later. The unit tests run on any system:

```sh
go vet ./...
go test ./...
```

CI also updates outdated images of every supported distribution
([test/container.sh](test/container.sh)) and runs an end-to-end test with systemd,
a broken update and a rollback ([test/e2e.sh](test/e2e.sh)). To run the first one
locally:

```sh
CGO_ENABLED=0 go build -o bin/patchtide ./cmd/patchtide
docker run --rm -v "$PWD/bin/patchtide:/patchtide:ro" -v "$PWD/test/container.sh:/test.sh:ro" debian:12.5 sh /test.sh
```

## Where things are

| Path | Content |
| --- | --- |
| `cmd/patchtide` | command line |
| `internal/engine` | policy, installation, verification, rollback, reports |
| `internal/pkgmgr` | apt, dnf and apk |
| `internal/runtimes` | package names, binaries and branches of each language |
| `internal/upstream` | Go and Node.js from the official archives |
| `internal/service` | outdated and broken systemd services |
| `internal/config` | configuration file |

To add a language, add an entry to `internal/runtimes/runtimes.go` and its package
names to the test. To add a package manager, implement `pkgmgr.Manager` and add an
image to the CI matrix.

## Guidelines

- No dependencies outside the standard library. This program runs as root on other
  people's servers.
- When in doubt, do less and report it.
- Every bug fix comes with a test.
