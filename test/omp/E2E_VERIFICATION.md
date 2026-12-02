# Oh My Pi (`omp`) Docker E2E Verification

## Summary

- **Date**: 2026-12-02
- **Branch**: `feat/omp` (verified on commit `2cec57a`)
- **Command**: `scripts/test-omp.sh -v`
- **Result**: **PASS** (`9.088s`)

## Environment

- **Container image**: `vandra-omp-test` (built from `test/omp/Dockerfile`)
- **`omp` binary**: `omp/19.4.1`
- **Go toolchain**: `go1.27.4 linux/amd64`
- **Docker Engine**: `29.10.1`
- **Isolation**: Throwaway `HOME` with an in-process fake OpenAI-compatible HTTP server (`httptest.Server`); no external account or model API calls during test execution.

## Verified Scenarios (`TestRealOmp`)

All assertions in `internal/app/omp/real_test.go` passed against the real `omp` ACP process:

1. **Basic turn with model and effort selection**: Sent a prompt with `Model: "fake/fake-2"` and `Effort: "low"` (mapped by ACP category `"thought_level"` -> `"thinking"`), confirmed session binding, applied settings, expected reply, and that the fake model received `fake-2`.
2. **Model and effort discovery**: Called `Agent.Models` and confirmed `fake/fake-2` is reported with non-empty effort options.
3. **Permission prompt and tool execution**: In `default` permission mode, triggered a `bash` tool call, verified `Ask` received a permission request with call ID, approved with `OPTION_KIND_ALLOW_ONCE`, verified the command wrote `out.txt`, and confirmed the follow-up reply.
4. **Mode switching (`plan`)**: Switched session permission to `plan` and completed a turn applying `session/set_mode` without error.
5. **Turn cancellation**: Started a hanging turn (`VANDRA-HANG`), canceled its context after 2s, and verified `Turn` returned `context.Canceled` within the 15s deadline.
6. **History and transcript replay**: Verified `Agent.History` includes the native session ID and that a fresh agent instance with a separate plugin directory replays the transcript containing the prior assistant reply.

## Raw Output

```text
=== RUN   TestRealOmp
--- PASS: TestRealOmp (9.08s)
PASS
ok  	github.com/Bowl42/vandra/internal/app/omp	9.088s
```
