# Working in this repository

The rules and the map. The depth is in [`docs/`](docs/README.md): read the page
for the part you are changing before you change it.

| You are changing | Read first |
|---|---|
| anything, the first time | `docs/architecture.md` (package map, locking) and `docs/design-choices.md` (what was decided, and rejected) |
| the vault, keys, recovery | `docs/design/vault.md`, `docs/design/cryptography.md` |
| parts, chunks, placement | `docs/design/data-pipeline.md`, `docs/design/placement.md` |
| a cloud backend | `docs/design/providers.md`, and `docs/design/cloud-backends.md` for the recipe |
| the HTTP API or the CLI | `docs/reference/api.md`, `docs/reference/cli.md` |
| an app or a front end | `docs/design/android.md`, `gallery.md`, `sand-tv.md`, `immich.md` |
| the build, tests, a release | `docs/developer-guide.md` |

## Layout

- `cmd/sand`, `internal/`: **SAND Vault**, one static Go binary holding the
  CLI, the HTTP server, WebDAV and the web client.
- `web/`: the web client (React, Vite), built into `internal/server/dist/`,
  which is committed and embedded.
- `apps/android`, `apps/gallery`, `apps/firetv`: the SAND Vault phone app, SAND
  Gallery and SAND TV, in Kotlin.
- `tests/`: the pytest end-to-end suite, which drives the real binary.

## Commands

```bash
make build                       # web client, then the binary with it embedded
make build-go                    # the binary alone, with the committed web client
go test ./internal/vault/...     # one package while you work
make test                        # every Go test
go vet ./... && gofmt -l cmd internal    # the only static checks; gofmt prints nothing
(cd web && npm ci && npm test)   # the web client's tests
make test-deps && make test-e2e  # pytest over the CLI, the API and the browser
make test-android test-gallery   # the phone apps' logic; no Android SDK needed
```

**CI runs none of the full Go suite, `go vet`, the web tests or the e2e suite.**
Run what your change touches, and say in the pull request what you ran.

Give every server or command you try a throwaway vault, with `--vault` or
`SAND_VAULT`. The default, `~/.sand/vault.sand`, is the real one. Three **local
folder** accounts exercise the real path with no credentials.

## Invariants

Breaking one of these breaks the product's security promise. It is not a
refactor. `CONTRIBUTING.md` has the list with its reasons.

- **`internal/provider` never sees plaintext**: only opaque blobs and keys.
- **No account holds two parts of one file** under the default `strict` policy.
- **Nothing readable is written to the vault file**, names included.
- **No network I/O while the vault's `mu` is held.** Snapshot, release, do the
  I/O, re-take the lock to commit, and re-check that the vault is unlocked.
- **The version is assembled only in `scripts/version.mjs`.**

## What goes in with a change

- **A test, always**, beside the code (`*_test.go`, `web/src/*.test.js`), and in
  `tests/` when a whole flow changed.
- **The docs that describe it**, in the same commit: the reference page for an
  endpoint, command or flag, the guide page for what a person sees, the design
  page for how it works. A new package gets a row in the package map.
- **The rebuilt `internal/server/dist/`** after any change under `web/src`
  (`make build-web`).
- **The redrawn icons** after a change to an artwork in `brand/` (`make icons`).

## How the code is written

- **Small packages with one job** and a narrow API, opening with a
  `// Package x …` comment that says what the job is and why it is done so.
  Prefer a new package to widening one that owns something else.
- **Comments give the reason** for a choice, not the mechanics.
- **Fakes are real servers run in-process** (`s3test`, `sftptest`, `httptest`),
  not mocks; there is no mocking or assertion library. Golden values pin a
  format.
- **Time is injected** as a `now func() time.Time` field where it decides the
  outcome, so a test can hold it still.
- **Optional capabilities are interfaces the caller checks for**, not methods
  every backend stubs.
- **Standard library first**, and no cloud SDKs: a new module needs a good
  reason. **No CGO.**
- **API JSON is `snake_case`**, and a request field the server does not know is
  refused.
- **The web client is plain JSX** with inline styles: no TypeScript, no
  stylesheet, nothing loaded from a third party. Logic worth testing goes in a
  `.js` module in `web/src`, out of the component.
- **In the phone apps, decisions go in `:core`**, plain Kotlin tested on the
  JVM. `:app` is the Android shell around it.

## Commits and pull requests

- Subjects are `type(scope): summary`, such as `fix(vault): …` or
  `feat(web): …`, and say what changed for the person using it. The body says
  why, in prose.
- One change per pull request, **squash-merged**, so a pull request is one
  commit on `main`. The patch number is the commit count, so a pull request that
  cuts a release names `main`'s count plus one. If another lands first, the
  number has to move.
- Only a pull request that cuts a release adds a section to `CHANGELOG.md`:
  pushing one to `main` publishes the version it names.

## Every commit must be signed off — no exceptions

`.github/workflows/dco.yml` fails a pull request if **any** commit in it lacks a
`Signed-off-by` trailer that matches that commit's own author exactly. The
sign-off is how a contributor accepts the CLA (`CLA.md`), so this is not a
formatting rule to be waived — a commit without it cannot be merged.

Always commit with:

```bash
git commit -s
```

The trailer it writes has to match the commit author character for character:

```
Author:            Claude <noreply@anthropic.com>
Signed-off-by:     Claude <noreply@anthropic.com>
```

so if `user.name` or `user.email` changes, the sign-off has to change with it.

Belt and braces for a fresh clone or a fresh container, which is where this gets
forgotten:

```bash
git config format.signOff true    # every `git commit` signs off, with or without -s
```

If commits have already been made without it, fix them before pushing rather
than adding an extra commit:

```bash
git rebase --signoff origin/main
git push --force-with-lease
```

Amending or rebasing keeps the sign-off only if the amend also passes `-s` (or
`format.signOff` is on), so check `git log -1 --format=%B` after either.

## Release notes say what the tests cover

Every `## vYEAR.MONTH.PATCH` section in `CHANGELOG.md` ends with a
`### Test coverage` subsection. Measure it on the release commit's tree, do not
carry the last release's numbers forward:

```bash
go test -count=1 -coverprofile=coverage.out ./...
go tool cover -func=coverage.out | tail -1      # total statement coverage
(cd web && npm test)                            # the web client's tests
```

The subsection gives the total, the packages under 70%, the number of web
tests, what the release added tests for, and any test that fails on that tree.
See "Releases" in `docs/developer-guide.md`.
