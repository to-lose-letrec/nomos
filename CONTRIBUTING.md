# Contributing

Thanks for looking. Bug reports, specs that nomos gets wrong, and pull requests
are all welcome.

## The most useful reports

- **A false alarm.** nomos reported a contradiction that is not one. Include the
  two sentences and the output of `nomos check --format=json`, which contains
  the lifted constraints. A false alarm is treated as the most serious kind of
  bug.
- **A miss.** Two requirements that conflict and that nomos stayed silent on.
  Include the sentences and, if you can, the lift (`--lift-dump <dir>`). Many
  misses are the model's reading and not a bug, but the ones that are not are
  worth finding.
- **A wrong "all clear".** Any run that exits 0 when it should not have.

## Building and testing

You need Go 1.26 or later and `z3` on `PATH`.

```
make nomos       # build ./nomos
make test        # fast suite
make verify      # soundness gate, whole-document precision corpus, demo
make lint        # golangci-lint
```

`make integration` runs the full suite and `make race` runs the fast suite
under the race detector. No test needs a model or a network connection.

## Releases

Pushing a version tag makes a release:

```
git tag v1.2.3
git push origin v1.2.3
```

The `release` workflow runs the full suite, the soundness gate over 6,000
synthesized specs, the wire-contract pin and the container build on the tagged
commit. Only if all of them pass does it build the binaries for Linux and macOS,
write `checksums.txt`, and publish a GitHub release for the tag. A tag with a
hyphen, such as `v1.2.3-rc.1`, is published as a pre-release.

`make dist VERSION=v1.2.3` builds the same archives locally into `dist/`. The
`test` workflow builds them on every push too and keeps them for 14 days as a
workflow artifact.

## What a change has to keep true

- `nomos corpus matrix --gate --count=400` stays at zero false positives and
  zero false negatives.
- The whole-document precision corpus stays clean
  (`go test ./internal/check/ -run WholeDocPrecision`).
- The JSON report stays compatible, or `schema_version` changes
  ([docs/contract.md](docs/contract.md)). `TestEnvelopeSchemaContract` fails
  first if you change a field.
- The default behaviour of `nomos check` does not change without a reason
  stated in the pull request. `TestDemoMatchesGolden` pins a full transcript.

If you fix a false alarm, add the lifts that caused it as a regression fixture.
`testdata/real/whole/README.md` shows the pattern.

## Adding fixtures

- **A clean real-world spec**: `testdata/real/whole/README.md`.
- **A labelled excerpt** (clean, injected contradiction, or naturally occurring
  one): `testdata/real/README.md`. Quote the source exactly and cite it. Text
  from RFCs is reproduced under the IETF Trust Legal Provisions; see the
  attribution section in that README.

## Style

- `gofmt`, `go vet` and the linter must be clean.
- Comments say what the code does and why. Leave history to the commit log.
- Documentation states what is true now, with the command that shows it.

## Licence

By contributing you agree that your contribution is licensed under the
Apache License 2.0, as in [LICENSE](LICENSE).
