# Claude Code auto memory checks

Run `scripts/test-claude.sh -v` for the isolated Docker test. To check a
locally installed Claude Code as a non-root user, run
`go test -tags claudereal -run '^TestRealClaudeAutoMemory$' -count=1 -v ./internal/app/claude`.
Both use temporary homes, synthetic data and a local fake model.

## Initial request

In a separate stream-json experiment on Claude Code 2.1.327, we counted a
unique marker seeded in the project's `memory/MEMORY.md` in the first
request sent to the model.

| Configuration                            | Marker count |
| ---------------------------------------- | -----------: |
| Clean default                            |            1 |
| Explicit on                              |            1 |
| Only `autoMemoryEnabled: false`          |            0 |
| Only `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` |            0 |
| Both disable settings                    |            0 |

We found no independent switch for disabling only automatic writes.
One additional 2.1.327 experiment set the disable flag inside the
`env` object in user settings. This prevented directory creation even
with `autoMemoryEnabled: true` and a clean parent environment.

## Adapter checks

The adapter tests exercise the following cases with real Claude Code.
The fake model returns only text except in the explicit write case.

- **On** starts with `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` in the parent
  environment and `autoMemoryEnabled: false` in user settings. The model
  receives the index marker. **Off** starts with an enabled user setting.
  No request contains the marker and the directory contents stay unchanged.
- **Filesystem control** starts without a memory directory or a marker.
  Claude Code itself creates the directory with on. The directory stays
  absent with off. This measures an automatic filesystem operation independently
  of reading the index. It does not predict when a live model would save notes.
- **Explicit operations with off** load a project-local `@` import and skip
  an unapproved external import. The test grants an explicit Write call
  and confirms the note on disk. The documented interactive approval step
  for external imports has not been tested here.
