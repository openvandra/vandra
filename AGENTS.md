# Working on Vandra

Vandra is a self-hosted workspace for the coding agents you already use
(Claude Code, Codex, pi). Agents run on your own machines; you drive them
from any device. There is no required server and no third-party account.

## Setup

Run `scripts/setup.sh` once in every checkout and worktree. It enables the
repository hooks.

## docs/

`docs/` is a local, ignored directory. Never commit it, copy from it or
reference its paths, in files, commit messages or pull requests; never
bypass the hooks (`--no-verify`) or force-add ignored paths. The hooks and
CI enforce this with `scripts/check-private.sh`.

## Language

English throughout: code, identifiers, comments, UI text, logs, errors, tests,
commit messages, pull requests. Localized UI text and language names may use
their target language.

## Architecture rules

- Three layers: transport and protocol are keywire's (`keywire` and its
  `state`), in Go and TypeScript; the application is Vandra's own package
  in each. Vandra depends on keywire only through its public packages, and
  on the application only through its facade; implementation lives under
  `internal/`. `make check` enforces this for Go, proto and TypeScript.
- The Node is the single authority for session state. Clients mirror state and
  submit intents; they never infer outcomes from silence, acks or disconnects.
- Connect agents through their native interfaces. Never run another model
  loop or rewrite agent transcripts. Agent credentials may be read, to say
  how an agent signs in; never write, copy, log or send them.
- Keep Claude Code's use of its account as a person's own would be: drive
  it only through its documented flags and the control requests its public
  SDK types declare, and have it make no requests of its own a person
  would not have it make. A feature that would need an internal request,
  or another model call on the account, reads what Claude Code already
  writes instead, or is left out.
- Agents are plugins. Each runs in a process of its own and speaks the
  agent plugin protocol with the Node, the agents Vandra ships included;
  the Node knows an agent only by what that protocol says, a capability
  it does not declare as absent.
- Every buffer and queue is bounded.
- No speculative interfaces; add a boundary when a real implementation
  and its consumer need it.
- No backwards-compatibility shims or migration chains before the first
  release.

## Code

- Small, single-purpose files. Comments only for non-obvious reasons.
- Validate at boundaries; no defensive code for impossible states.
- Tests cover the failure a change prevents, not its source text. Security
  paths (identity rejection, limits, cancellation) are tested alongside the
  working path. A change needs a few such tests, not one per branch; no
  tests that restate the implementation or repeat another layer's test.
- No tests of what the UI renders: markup, text, labels, classes or
  layout. Look at the page instead. Logic behind a page (parsing,
  validation, state, protocol handling) lives in plain modules and is
  tested there.
- The Docker end-to-end scripts (`scripts/test-*.sh`) run once, when a
  piece of work is finished, and only those whose area it touched; not
  after each change.
- Test fixtures are synthetic. Never commit real transcripts, paths, machine
  names, keys or tokens.
- Never drive a real agent with a real account in tests. After changing
  `internal/app/codex`, run `scripts/test-codex.sh`: it runs a real Codex in
  Docker against a fake model, with a throwaway home. After changing
  `internal/app/pi`, run `scripts/test-pi.sh`, which does the same for pi.
  After changing `internal/app/acp`, `internal/app/acpagent` or
  `internal/app/agy`, run `scripts/test-agy.sh`, which does the same for
  agy against a fake Gemini API. After changing `internal/app/acp`,
  `internal/app/acpagent` or `internal/app/omp`, run `scripts/test-omp.sh`,
  which does the same for omp against a fake model. After changing how
  agents are installed or updated (`internal/app/internal/agentcatalog`,
  `internal/app/agent_plan.go`, `internal/app/agent_operations.go`), run
  `scripts/test-agent-update.sh`: it updates older releases of real agents,
  installed by their vendors' installers in Docker, with no account; it
  needs the network to the vendors' download hosts.

## Web UI

- `apps/web` uses shadcn's `base-nova` components with the theme from the
  `Bowl42/agentui` registry. Styling comes only from them: no colours,
  sizes or tokens of our own in `styles.css`. Vandra's own views keep to
  agentui's grid: sizes, space, type, glyphs, opacity, motion and layers
  on its steps; pages in its column, settings fields on its columns.
  `make check` runs its `scripts/check-grid.ts` over `apps/web/src`.
- Components and hooks written by the shadcn CLI are never edited: compose
  them in Vandra's own components, under `src/sessions` and `src/shared`.
  They are everything in `src/components` but the blocks below, `src/hooks`,
  `src/styles.css` and, in `src/lib`, `utils.ts`, `highlighter.tsx`,
  `unified-diff.ts`, `describe-command.ts`, `dictation.ts`,
  `message-scroller-primitive.tsx`, `phone-sheet.tsx`, `full-screen.ts` and
  `zoom.ts`; and
  `scripts/check-grid.ts`.
  Never write a component of our own where agentui has one. agentui is
  generic and knows nothing of Vandra: views specific to Vandra (pages,
  Node and project choices) are composed here from its parts. agentui is
  the `@bowl42` registry in `components.json`, pinned to a release's full
  commit SHA in its URL; to update, change the SHA. Add or update with
  `GITHUB_TOKEN=$(gh auth token) pnpm dlx shadcn@latest add --overwrite
  @bowl42/<name> …`, every item in one call.
- Blocks (`src/components/agent-app`, `src/components/agent-turn.tsx`) are
  starting points Vandra owns and may change, with the same styling rule.
  Map Vandra's protocol onto their props in Vandra's own components.

## Releases

Releases are built and published with `scripts/release.sh`; how, and what
Nodes and the website depend on, is in `RELEASING.md`.

## Git

- Conventional Commits: `type(scope): description`, focused on why.
- One concern per commit.
- Generated code (protobuf) is committed; CI fails if it is stale.
