# Contributing

Thanks for helping. This page says how to build syp, how to test it, and what a pull request needs.

## What's in the repository

| Folder | What |
|---|---|
| `cmd/syp` | The program: the server, the worker (`syp worker`) and the mount helper (`syp helper`) |
| `internal/` | The Go packages: `api` (HTTP routes), `flow` (workflows), `jobs`, `library`, `safety`, `remote` (workers) and more |
| `ui/` | The web page: React, TypeScript and Vite |
| `internal/ui` | Embeds the built web page into the Go program |
| `deploy/install.sh` | The installer the one-line install runs |
| `docs/` | The user guides |

## Build

You need Go (the version in `go.mod`) and Node.js (the version in `ui/.nvmrc`).

The web page is built into the Go program, so build it first:

```sh
cd ui
npm ci
npm run build        # writes ../internal/ui/dist
cd ..
go build -o syp ./cmd/syp
```

A program built without the web page serves a page that says the interface is not built.

To run it, give it a data folder. It listens on `127.0.0.1:8484` unless you pass `-listen`:

```sh
./syp -data ./data
```

It finds ffmpeg and ffprobe in the `-ffmpeg` folder, then `$SYP_FFMPEG_DIR`, then `/opt/syp/ffmpeg`, then `PATH`. The
tests and CI use ffmpeg 8.

### Working on the web page

```sh
cd ui
npm run dev          # http://localhost:5173
```

The dev server sends `/api` to `http://127.0.0.1:8484`, or to the address in `SYP_URL`. Add `?api=mock` to the page's
address to use made-up sample data with no server.

The build output in `internal/ui/dist` is not tracked. Don't commit it: add the files you changed by name.

## Test

Go:

```sh
go vet ./...
go test ./...
test -z "$(gofmt -l .)"
```

Tests whose names start with `TestReal` run the real ffmpeg; they skip when it is missing. Set `SYP_REQUIRE_FFMPEG=1`
to make a missing ffmpeg a failure instead.

The API's answers are pinned in `internal/api/testdata/contract`. If you change one on purpose, run
`go test ./internal/api` to write the new answers, and commit them.

The web page:

```sh
cd ui
npx tsc -b           # type check
npm test             # unit tests
npm run build
npm run contract     # the page's types against the API's pinned answers
```

### What CI runs

Every pull request to `dev` or `main` runs `.github/workflows/ci.yml`:

- **ui**: install, type check, `npm test`, build, `npm run contract`.
- **go**: builds the web page, then `go vet`, `go test -race ./...`, checks the contract answers are committed, runs
  a bind-mount test in a user namespace, checks `gofmt`, and runs every `TestReal` test against a pinned ffmpeg 8
  (none may skip).
- **e2e**: builds syp, starts it on a fresh data folder, and walks the real page in a browser with Playwright
  (`npm run e2e:real`), including a conversion.
- **go-build**: `go build ./...` and `go test ./...` on Windows and macOS.
- **shellcheck**: `deploy/*.sh` and `deploy/test/*.sh`.

`main` and `dev` are protected: every change lands through a pull request with all six checks green, on a branch
that is up to date with its base.

## Pull requests

- Target the `dev` branch. `main` holds published releases only: it takes a release pull request from `dev`
  ("Release vX.Y.Z"), and the release is tagged on `main`.
- One concern per pull request: one fix or one feature, small enough to review in one sitting. Something else you
  notice goes in its own issue or pull request.
- CI must be green before a merge.
- Add or change tests with the behaviour they cover. Don't weaken a test to make it pass; say why it disagrees.
- If you change `deploy/install.sh`, test it on a fresh Debian or Ubuntu machine, not only with shellcheck.
- Keep tokens, passwords, real addresses and personal paths out of code, tests, logs and screenshots.
- Start new Go files with the license line that most of them have:
  `// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.`

To report a bug, see [Reporting bugs](docs/reporting-bugs.md). Security problems go through
[private vulnerability reporting](https://github.com/PeiceOfToast/shrink-your-shit/security/advisories/new) (see [SECURITY.md](SECURITY.md)), never a public issue.
