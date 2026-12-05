# Contributing

The CLI is the shipped surface of this repository. Bug reports, failing test
cases, and documentation corrections are all useful; you do not need to propose
a large feature first.

For anything that changes behavior — a new command, flag, or wire format — open
an issue before writing code so the design is settled before the diff.

## Requirements

- Go 1.24 or newer (`cli/go.mod` pins the minimum)
- Node 22 and pnpm 12.15.0 only if you are touching the website build; the CLI
  does not need them

## Working on the CLI

```bash
cd cli
make build          # static binary at cli/dist/codypaste
make test           # go test ./... -count=1
make lint           # go vet + gofmt check
make race           # go test -race, needs cgo
```

Run `make build` before opening a pull request and check the binary starts:

```bash
./dist/codypaste version
./dist/codypaste serve lesson.py --offline
```

## What CI enforces

`.github/workflows/ci.yml` runs on Linux and Windows:

- `go vet ./...` and `gofmt -l .` must be clean. A non-empty gofmt output fails
  the build, so run `make fmt` before committing.
- `go test ./... -count=1` must pass on both operating systems.
- The binary must build with `-trimpath` and print a version.

Tests run on Windows as well as Linux because the file handling, locking, and
path rules differ enough that a Linux-only pass proves little.

## Commits

Write the subject in the imperative mood, as if completing the sentence "this
commit will…": `Add --preview to serve`, not `Added` or `Adds`.

Keep the subject under 72 characters. Use the body to explain why the change is
needed and what the alternative was; the diff already shows the what. Wrap the
body at 72 characters.

Group related changes into one commit and unrelated changes into several. If a
commit needs the word "and" twice to describe it, it is probably two commits.

## Pull requests

Keep a pull request focused on one change. In the description, state the problem,
the approach, and how you verified it. Include the commands you ran.

Reference the issue it closes. If it changes behavior, update `CHANGELOG.md`
under `## [Unreleased]` in the same pull request.

## Documentation

`docs/` defines intended behavior before code exists for it, so it runs ahead of
the implementation. When a change makes a document wrong, fix the document in
the same pull request. See the [docs index](./docs/README.md) for the status
legend and the conventions each document follows.

## License

Contributions are accepted under [AGPL-3.0](./LICENSE). By opening a pull
request you agree to license your contribution under the same terms.

## Code of conduct

Participation is covered by [CODE_OF_CONDUCT.md](./CODE_OF_CONDUCT.md).
