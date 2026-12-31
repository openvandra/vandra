# Contributing

Thanks for your interest in contributing to Vandra. Before opening a pull
request, read [AGENTS.md](AGENTS.md) for architecture, code, and web UI rules;
they apply to both human and AI contributors.

Do not report security vulnerabilities in public issues or pull requests. See
[SECURITY.md](SECURITY.md) for private reporting instructions.

## Prerequisites

- **Go** `1.27.5` (see [go.mod](go.mod))
- **Node.js** `>= 24` and **pnpm** `11.7.0` (see [package.json](package.json))
- **Python 3** (used by pre-commit checks, protobuf normalization, and handshake tests)
- **Gitleaks** `8.30.1` (required by the pre-commit secret scan hook)
- **golangci-lint** v2 and **buf** v2 (required by `make lint` and `make gen`)

Optional tools:

- **Docker** for isolated agent end-to-end tests (`scripts/test-*.sh`)
- **Xcode** for macOS and iOS shell builds (`make macos`, `make ios`)
- **Rust/Cargo** and **NSH CLI** `0.8.1` for `make macos` (see [native setup](apps/nsh/README.md))
- **JDK 21** and the **Android SDK** for Android builds (`make android`)

## Setup

Run the setup script once in each checkout or worktree to enable the repository
Git hooks, then install JavaScript dependencies:

```sh
scripts/setup.sh
pnpm install --frozen-lockfile
```

The pre-commit hook runs Gitleaks and checks your local Git `user.email`.
Configure a GitHub noreply address before committing:

```sh
git config user.email "<id>+<username>@users.noreply.github.com"
```

## Build and run

Build the `vandra` binary with the web client and relay Worker embedded:

```sh
make vandra
```

Individual build targets in [Makefile](Makefile):

- `make web` — build the web client into `internal/webui/dist`
- `make relay-worker` — bundle the Cloudflare relay Worker into `internal/cloudflare/dist`
- `make linux`, `make macos`, `make windows-zip`, `make windows-app`, `make ios`, `make android` — platform packages and app shells

Run a local Node using the built-in simulated agent (no external agent account required):

```sh
bin/vandra node --agents fake
```

To offer agents installed on your machine instead:

```sh
bin/vandra node --agents auto
```

To run the web client dev server while iterating on UI code:

```sh
pnpm --filter @vandra/web dev
```

## Tests and checks

Run the full check suite before opening a pull request:

```sh
make check
```

`make check` runs:

- `make private` — checks repository privacy guards (`scripts/check-private.sh tree`)
- `make layers` — enforces Go, protobuf, and TypeScript layer boundaries (`go run ./scripts/checklayers`)
- `make generated` — verifies committed generated code matches the schemas
- `make lint` — runs `go vet ./...`, `golangci-lint run`, `buf lint`, `pnpm exec biome check .`, `pnpm typecheck`, `pnpm --filter @vandra/web check:grid`, and `node apps/web/scripts/check-private-errors.mjs`
- `make test` — runs `VANDRA_TEST_REMOTE=1 go test -race ./...`, the broker benchmark, and `pnpm test`
- `make windows` — cross-builds and vets Go packages for Windows (`amd64` and `arm64`)

Other useful targets:

- `make fmt` — format TypeScript, JSON, and CSS and apply safe Biome fixes (Go formatting is checked with `gofmt` via `golangci-lint`)
- `make test-handshake` — run the frame-bound handshake check

For changes touching specific agent adapters or agent updates, run only the
relevant Docker end-to-end script once the change is ready (never test with a
real account; see [AGENTS.md](AGENTS.md)): `scripts/test-claude.sh`,
`scripts/test-codex.sh`, `scripts/test-pi.sh`, `scripts/test-agy.sh`,
`scripts/test-omp.sh`, or `scripts/test-agent-update.sh`.

## Regenerating code

After modifying protobuf schemas in `proto/vandra/app/v1/` or HTTP/MCP API
definitions in `internal/app/internal/api/`, regenerate the Go, TypeScript, and
OpenAPI outputs:

```sh
make gen
```

This updates `internal/apppb`, `packages/app/src/gen`, and
`internal/app/internal/api/openapi.json`. Stage and commit the regenerated files
with your change; `make generated` fails if generated code is stale or unstaged.

## Issues and pull requests

- **Discuss large changes first.** Open an issue before starting large
  refactors, new features, or protocol changes.
- **One concern per pull request.** Keep each PR and commit focused on a single
  change. Use Conventional Commits (`type(scope): description`), explaining why.
- **Rebase, do not merge `main`.** Rebase your topic branch onto `main` so the
  secret scan checks only your commits.
- **Include tests.** Cover bug fixes and behavior changes, including failure
  and security paths alongside the working path. Use synthetic fixtures only;
  never commit real transcripts, credentials, tokens, private IPs, or local
  home paths.
- **Document verification.** List the checks you ran and their results in the
  PR description. Update affected manuals in `apps/web/src/manuals/` when
  changing user workflows or the API.
- **Scrub logs and screenshots.** Remove credentials, tokens, keys, invitation
  links, local paths, and personal information before posting logs or
  screenshots in issues or pull requests.

## License of contributions

There is no agreement to sign. By submitting a contribution, you agree to
license it under the project's [AGPL-3.0](LICENSE) license, and you confirm
that you have the right to do so. You keep the copyright to your work.
