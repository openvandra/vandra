import { create } from "@bufbuild/protobuf";
import {
  AppliedPermissionSchema,
  SessionSchema,
  SessionState,
  TurnSchema,
  TurnViaSchema,
} from "@vandra/app";
import { describe, expect, test } from "vitest";
import {
  guestPermissionApplyFailed,
  hasPendingModelOrEffort,
  joinNotices,
  pendingPermissionNotice,
  permissionApplyError,
  permissionApplyFailure,
} from "./pendingTurnSettings.ts";

describe("permissionApplyError, permissionApplyFailure and joinNotices", () => {
  test("matches applied.revision against session.permissionRevision and hides raw error from guests", () => {
    const matching = create(SessionSchema, {
      permission: "ask",
      permissionRevision: 2n,
      applied: create(AppliedPermissionSchema, { level: "full", revision: 2n, error: "failed" }),
    });
    expect(permissionApplyError(matching)).toBe("failed");
    expect(permissionApplyFailure(matching)).toEqual({ error: "failed", activeLevel: "full" });
    expect(guestPermissionApplyFailed(matching)).toBe(true);

    const sameLevel = create(SessionSchema, {
      permission: "ask",
      permissionRevision: 2n,
      applied: create(AppliedPermissionSchema, { level: "ask", revision: 2n, error: "failed" }),
    });
    expect(permissionApplyFailure(sameLevel)).toEqual({ error: "failed", activeLevel: "" });

    const stale = create(SessionSchema, {
      permission: "ask",
      permissionRevision: 3n,
      applied: create(AppliedPermissionSchema, { level: "full", revision: 2n, error: "failed" }),
    });
    expect(permissionApplyError(stale)).toBe("");
    expect(permissionApplyFailure(stale)).toBeUndefined();
    expect(guestPermissionApplyFailed(stale)).toBe(false);
  });

  test("keeps downgrade applyError and permissionError visible alongside an existing modelError", () => {
    const session = create(SessionSchema, {
      state: SessionState.RUNNING,
      permission: "ask",
      permissionRevision: 2n,
      applied: create(AppliedPermissionSchema, {
        level: "full",
        revision: 2n,
        error: "plugin refused downgrade",
      }),
    });
    const failure = permissionApplyFailure(session);
    expect(failure).toEqual({ error: "plugin refused downgrade", activeLevel: "full" });
    expect(pendingPermissionNotice(session)).toBeUndefined();

    const combined = joinNotices({
      permissionError: "conflict",
      applyError: `still ${failure!.activeLevel}: ${failure!.error}`,
      modelError: "model rejected",
    });
    expect(combined).toContain("conflict");
    expect(combined).toContain("still full: plugin refused downgrade");
    expect(combined).toContain("model rejected");
  });
});

describe("pendingPermissionNotice", () => {
  test("distinguishes active running level from next-turn chosen level", () => {
    const deferred = create(SessionSchema, {
      state: SessionState.RUNNING,
      permission: "full",
      permissionRevision: 2n,
      applied: create(AppliedPermissionSchema, { level: "ask", revision: 1n }),
    });
    expect(pendingPermissionNotice(deferred)).toEqual({ running: "ask", chosen: "full" });

    const synced = create(SessionSchema, {
      state: SessionState.RUNNING,
      permission: "full",
      permissionRevision: 2n,
      applied: create(AppliedPermissionSchema, { level: "full", revision: 2n }),
    });
    expect(pendingPermissionNotice(synced)).toBeUndefined();

    const idle = create(SessionSchema, {
      state: SessionState.IDLE,
      permission: "full",
      permissionRevision: 2n,
      applied: create(AppliedPermissionSchema, { level: "ask", revision: 1n }),
    });
    expect(pendingPermissionNotice(idle)).toBeUndefined();

    const failed = create(SessionSchema, {
      state: SessionState.RUNNING,
      permission: "full",
      permissionRevision: 2n,
      applied: create(AppliedPermissionSchema, { level: "ask", revision: 2n, error: "failed" }),
    });
    expect(pendingPermissionNotice(failed)).toBeUndefined();
  });
});

describe("hasPendingModelOrEffort", () => {
  test("detects mid-turn model and effort edits from the Node Turn record across reloads and clients", () => {
    const runningTurn = create(TurnSchema, {
      model: "sonnet",
      effort: "low",
    });
    const unchanged = create(SessionSchema, {
      state: SessionState.RUNNING,
      model: "sonnet",
      effort: "low",
    });
    expect(hasPendingModelOrEffort(unchanged, runningTurn)).toBe(false);

    // Changing only effort mid-turn persists across reload and cross-client mirrors.
    const effortChanged = create(SessionSchema, {
      state: SessionState.RUNNING,
      model: "sonnet",
      effort: "high",
    });
    expect(hasPendingModelOrEffort(effortChanged, runningTurn)).toBe(true);

    // Changing model mid-turn also shows next-turn notice.
    const modelChanged = create(SessionSchema, {
      state: SessionState.RUNNING,
      model: "opus",
      effort: "low",
    });
    expect(hasPendingModelOrEffort(modelChanged, runningTurn)).toBe(true);

    // Idle clears the notice.
    const idle = create(SessionSchema, {
      state: SessionState.IDLE,
      model: "opus",
      effort: "high",
    });
    expect(hasPendingModelOrEffort(idle, runningTurn)).toBe(false);
  });

  test("falls back to via.model for older turns recorded without Turn.model", () => {
    const session = create(SessionSchema, {
      state: SessionState.RUNNING,
      model: "model-b",
    });
    const runningTurn = create(TurnSchema, {
      via: create(TurnViaSchema, { model: "model-a" }),
    });
    expect(hasPendingModelOrEffort(session, runningTurn)).toBe(true);
    expect(
      hasPendingModelOrEffort(create(SessionSchema, { ...session, model: "model-a" }), runningTurn),
    ).toBe(false);
  });
});
