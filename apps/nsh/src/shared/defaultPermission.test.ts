import { create } from "@bufbuild/protobuf";
import { AgentSchema, PermissionRisk, SessionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { nativeDraftChoices } from "../client/draft-choices.ts";
import {
  type DefaultPermissionPreference,
  draftPermissionIssue,
  isDefaultPermissionPreference,
  resolveUnifiedPermission,
} from "./defaultPermission.ts";
import { changeDraftChoice, draftChoices } from "./draftChoices.ts";

const claude = create(AgentSchema, {
  id: "claude",
  name: "Claude",
  permissions: [
    { id: "plan", label: "Plan", risk: PermissionRisk.READ_ONLY },
    { id: "default", label: "Ask", risk: PermissionRisk.ASK, default: true },
    { id: "acceptEdits", label: "Accept edits", risk: PermissionRisk.AUTO_EDIT },
    { id: "bypassPermissions", label: "Full access", risk: PermissionRisk.FULL },
    { id: "dangerous", label: "Dangerous", risk: PermissionRisk.FULL },
  ],
});

const codex = create(AgentSchema, {
  id: "codex",
  name: "Codex",
  permissions: [
    { id: "read-only", label: "Read only", risk: PermissionRisk.READ_ONLY },
    { id: "workspace", label: "Workspace", risk: PermissionRisk.AUTO_EDIT, default: true },
    { id: "full", label: "Full access", risk: PermissionRisk.FULL },
    { id: "dangerous", label: "Dangerous", risk: PermissionRisk.FULL },
  ],
});

const agy = create(AgentSchema, {
  id: "agy-herdr",
  name: "Antigravity",
  permissions: [
    { id: "plan", label: "Plan", risk: PermissionRisk.READ_ONLY },
    { id: "default", label: "Default", risk: PermissionRisk.ASK, default: true },
    { id: "accept-edits", label: "Accept edits", risk: PermissionRisk.AUTO_EDIT },
    { id: "auto", label: "Auto", risk: PermissionRisk.AUTO_EDIT },
    { id: "dangerous", label: "Dangerous", risk: PermissionRisk.FULL },
  ],
});

const omp = create(AgentSchema, {
  id: "omp",
  name: "Oh My Pi",
  permissions: [
    { id: "default", label: "Default", risk: PermissionRisk.FULL },
    { id: "dangerous", label: "Dangerous", risk: PermissionRisk.FULL },
  ],
});

test("isDefaultPermissionPreference validates only supported unified tiers", () => {
  for (const tier of [
    "last-used",
    "read-only",
    "ask",
    "auto-edit",
    "full",
    "dangerous",
  ] satisfies DefaultPermissionPreference[]) {
    expect(isDefaultPermissionPreference(tier)).toBe(true);
  }
  expect(isDefaultPermissionPreference("acceptEdits")).toBe(false);
  expect(isDefaultPermissionPreference("")).toBe(false);
  expect(isDefaultPermissionPreference(undefined)).toBe(false);
});

test("resolveUnifiedPermission maps unified tiers across agents and refuses to escalate", () => {
  expect(resolveUnifiedPermission(claude, "last-used")).toEqual({ kind: "inherit" });
  expect(resolveUnifiedPermission(claude, "read-only")).toEqual({ kind: "matched", id: "plan" });
  expect(resolveUnifiedPermission(claude, "ask")).toEqual({ kind: "matched", id: "default" });
  expect(resolveUnifiedPermission(claude, "auto-edit")).toEqual({
    kind: "matched",
    id: "acceptEdits",
  });
  expect(resolveUnifiedPermission(claude, "full")).toEqual({
    kind: "matched",
    id: "bypassPermissions",
  });
  expect(resolveUnifiedPermission(claude, "dangerous")).toEqual({
    kind: "matched",
    id: "dangerous",
  });

  // Codex has no ASK level: "ask" steps down safely to "read-only" instead of escalating.
  expect(resolveUnifiedPermission(codex, "read-only")).toEqual({
    kind: "matched",
    id: "read-only",
  });
  expect(resolveUnifiedPermission(codex, "ask")).toEqual({ kind: "matched", id: "read-only" });
  expect(resolveUnifiedPermission(codex, "auto-edit")).toEqual({
    kind: "matched",
    id: "workspace",
  });
  expect(resolveUnifiedPermission(codex, "full")).toEqual({ kind: "matched", id: "full" });
  expect(resolveUnifiedPermission(codex, "dangerous")).toEqual({
    kind: "matched",
    id: "dangerous",
  });

  // AGY has no non-dangerous FULL level: "full" stays on "auto" and never escalates to "dangerous".
  expect(resolveUnifiedPermission(agy, "read-only")).toEqual({ kind: "matched", id: "plan" });
  expect(resolveUnifiedPermission(agy, "ask")).toEqual({ kind: "matched", id: "default" });
  expect(resolveUnifiedPermission(agy, "auto-edit")).toEqual({ kind: "matched", id: "auto" });
  expect(resolveUnifiedPermission(agy, "full")).toEqual({ kind: "matched", id: "auto" });
  expect(resolveUnifiedPermission(agy, "dangerous")).toEqual({
    kind: "matched",
    id: "dangerous",
  });

  // OMP only offers FULL + dangerous: safer tiers are unsupported rather than silently escalating.
  expect(resolveUnifiedPermission(omp, "read-only")).toEqual({ kind: "unsupported" });
  expect(resolveUnifiedPermission(omp, "ask")).toEqual({ kind: "unsupported" });
  expect(resolveUnifiedPermission(omp, "auto-edit")).toEqual({ kind: "unsupported" });
  expect(resolveUnifiedPermission(omp, "full")).toEqual({ kind: "matched", id: "default" });
  expect(resolveUnifiedPermission(omp, "dangerous")).toEqual({
    kind: "matched",
    id: "dangerous",
  });

  // Custom plugin with UNSPECIFIED risk is never treated as safer than read-only.
  const unknownRisk = create(AgentSchema, {
    id: "custom-unknown",
    permissions: [{ id: "mystery", label: "Mystery", risk: PermissionRisk.UNSPECIFIED }],
  });
  expect(resolveUnifiedPermission(unknownRisk, "read-only")).toEqual({ kind: "unsupported" });
  expect(resolveUnifiedPermission(unknownRisk, "ask")).toEqual({ kind: "unsupported" });
  expect(resolveUnifiedPermission(unknownRisk, "full")).toEqual({ kind: "unsupported" });
  expect(resolveUnifiedPermission(unknownRisk, "dangerous")).toEqual({ kind: "unsupported" });

  // An agent with only "dangerous" never escalates unless "dangerous" is explicitly chosen.
  const onlyDangerous = create(AgentSchema, {
    id: "custom-dangerous",
    permissions: [{ id: "dangerous", label: "Dangerous", risk: PermissionRisk.FULL }],
  });
  expect(resolveUnifiedPermission(onlyDangerous, "full")).toEqual({ kind: "unsupported" });
  expect(resolveUnifiedPermission(onlyDangerous, "dangerous")).toEqual({
    kind: "matched",
    id: "dangerous",
  });
});

test("unsupported defaults never reuse dangerous history and require explicit per-draft choice", () => {
  const onlyDangerous = create(AgentSchema, {
    id: "custom-dangerous",
    permissions: [{ id: "dangerous", label: "Dangerous", risk: PermissionRisk.FULL }],
  });
  const history = [
    create(SessionSchema, {
      id: "s-danger",
      agent: "custom-dangerous",
      permission: "dangerous",
      createdMs: 100n,
    }),
  ];

  // Safer default does NOT fall back to previous session's "dangerous" permission.
  const blocked = nativeDraftChoices(
    [onlyDangerous],
    [],
    history,
    undefined,
    {},
    [onlyDangerous],
    "ask",
  );
  expect(blocked.permission).toBe("");
  expect(draftPermissionIssue(onlyDangerous, blocked.permission, "ask")).toBe("unsupported");

  // Same for OMP under "read-only": leaves permission unset and flags unsupported until confirmed.
  const ompBlocked = draftChoices([omp], [], [], {}, false, "read-only");
  expect(ompBlocked.permission).toBe("");
  expect(draftPermissionIssue(omp, ompBlocked.permission, "read-only")).toBe("unsupported");

  // Once the user explicitly chooses a permission for this draft, the block clears.
  const ompConfirmed = draftChoices([omp], [], [], { permission: "default" }, false, "read-only");
  expect(ompConfirmed.permission).toBe("default");
  expect(draftPermissionIssue(omp, ompConfirmed.permission, "read-only")).toBeUndefined();

  // A non-terminal plugin declaring no permissions cannot enforce an explicit default tier.
  const noPerms = create(AgentSchema, { id: "no-perms", permissions: [] });
  expect(resolveUnifiedPermission(noPerms, "read-only")).toEqual({ kind: "unsupported" });
  expect(draftPermissionIssue(noPerms, "", "read-only")).toBe("unavailable");
  expect(draftPermissionIssue(noPerms, "", "last-used")).toBeUndefined();

  // Terminal-only agents are not permission-gated coding agents.
  const term = create(AgentSchema, { id: "shell", terminal: true, permissions: [] });
  expect(resolveUnifiedPermission(term, "read-only")).toEqual({ kind: "inherit" });
  expect(draftPermissionIssue(term, "", "read-only")).toBeUndefined();

  // A captured permission ID that the agent no longer declares is rejected even if
  // another level matches the configured default.
  expect(draftPermissionIssue(claude, "removed-level", "read-only")).toBe("unsupported");
  expect(draftPermissionIssue(noPerms, "removed-level", "read-only")).toBe("unavailable");
});

test("temporary per-draft permission overrides only that draft and never alters global default", () => {
  const agents = [claude, codex, agy];
  // Previous conversation temporarily used "plan", but global default is "dangerous".
  const recentSessions = [
    create(SessionSchema, {
      id: "s1",
      agent: "claude",
      permission: "plan",
      createdMs: 200n,
    }),
    create(SessionSchema, {
      id: "s2",
      agent: "codex",
      permission: "read-only",
      createdMs: 100n,
    }),
  ];

  // A new conversation ignores the previous conversation's temporary "plan" and uses global default.
  const fresh = nativeDraftChoices(agents, [], recentSessions, undefined, {}, agents, "dangerous");
  expect(fresh).toMatchObject({ agent: "claude", permission: "dangerous" });

  // Temporarily switching permission inside this draft affects only this draft.
  const temporary = nativeDraftChoices(
    agents,
    [],
    recentSessions,
    undefined,
    { agent: "claude", permission: "plan" },
    agents,
    "dangerous",
  );
  expect(temporary).toMatchObject({ agent: "claude", permission: "plan" });

  // Switching agent drops the temporary pick and maps the global default to the new agent.
  const switched = changeDraftChoice(
    agents,
    [],
    recentSessions,
    temporary,
    "agent",
    "agy-herdr",
    "auto-edit",
  );
  expect(switched).toMatchObject({ agent: "agy-herdr", permission: "auto" });

  // When global default is "last-used", recent conversation permission still applies as before.
  const lastUsed = draftChoices(
    agents,
    [],
    [{ agent: "claude", provider: "", model: "", effort: "", permission: "acceptEdits" }],
    {},
    false,
    "last-used",
  );
  expect(lastUsed).toMatchObject({ agent: "claude", permission: "acceptEdits" });

  // Under "last-used", if an explicit draft pick is removed by the plugin, fall back to
  // the agent default rather than silently reusing a dangerous historical session permission.
  const removedPick = draftChoices(
    agents,
    [],
    [{ agent: "claude", provider: "", model: "", effort: "", permission: "dangerous" }],
    { agent: "claude", permission: "removed-level" },
    false,
    "last-used",
  );
  expect(removedPick).toMatchObject({ agent: "claude", permission: "default" });
});
