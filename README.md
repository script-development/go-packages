# go-packages

Shared Go packages from Script.

The module `github.com/script-development/go-packages` uses the standard library only. Its `go.mod` requires nothing, and the gate fails if that changes.

## Versions

Releases are tags on `main`, `vX.Y.Z`. Depend on a tagged version, never on a pseudo-version or through a `replace`. To change this module and an app together, use a local `go.work`, which `.gitignore` keeps out of the repo.

## The gate

`scripts/gate.sh` runs gofmt, `go vet`, staticcheck, `go test -race`, and the check that `go.mod` requires and replaces nothing. CI runs it on every pull request and every push to `main`.

`pgwire`'s tests need a Postgres at `PGWIRE_TEST_URL`, as a role that may create roles, started with `pgwire/testdata/pg_hba.conf` as its `hba_file`. Without one they skip, unless `CI` is set: then they fail. CI starts a Postgres 17 for them, and `pgwire/testdata/tlscert` says how to start one with TLS.

## License

MIT. See [LICENSE](LICENSE).
