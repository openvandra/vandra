import { create } from "@bufbuild/protobuf";
import { AgentSchema, PermissionRisk, SessionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { nativeDraftChoices } from "../client/draft-choices.ts";
import {
  type DefaultPermissionPreference,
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

test("resolveUnifiedPermission maps unified tiers across all agents without escalating", () => {
  expect(resolveUnifiedPermission(claude, "last-used")).toBeUndefined();
  expect(resolveUnifiedPermission(claude, "read-only")).toBe("plan");
  expect(resolveUnifiedPermission(claude, "ask")).toBe("default");
  expect(resolveUnifiedPermission(claude, "auto-edit")).toBe("acceptEdits");
  expect(resolveUnifiedPermission(claude, "full")).toBe("bypassPermissions");
  expect(resolveUnifiedPermission(claude, "dangerous")).toBe("dangerous");

  // Codex has no ASK level: "ask" steps down safely to "read-only" instead of escalating.
  expect(resolveUnifiedPermission(codex, "read-only")).toBe("read-only");
  expect(resolveUnifiedPermission(codex, "ask")).toBe("read-only");
  expect(resolveUnifiedPermission(codex, "auto-edit")).toBe("workspace");
  expect(resolveUnifiedPermission(codex, "full")).toBe("full");
  expect(resolveUnifiedPermission(codex, "dangerous")).toBe("dangerous");

  // AGY has no non-dangerous FULL level: "full" stays on "auto" and never escalates to "dangerous".
  expect(resolveUnifiedPermission(agy, "read-only")).toBe("plan");
  expect(resolveUnifiedPermission(agy, "ask")).toBe("default");
  expect(resolveUnifiedPermission(agy, "auto-edit")).toBe("auto");
  expect(resolveUnifiedPermission(agy, "full")).toBe("auto");
  expect(resolveUnifiedPermission(agy, "dangerous")).toBe("dangerous");

  // OMP only declares FULL + dangerous: safer tiers still stay on non-dangerous "default".
  expect(resolveUnifiedPermission(omp, "read-only")).toBe("default");
  expect(resolveUnifiedPermission(omp, "ask")).toBe("default");
  expect(resolveUnifiedPermission(omp, "full")).toBe("default");
  expect(resolveUnifiedPermission(omp, "dangerous")).toBe("dangerous");

  // An agent with only "dangerous" never escalates unless "dangerous" is explicitly chosen.
  const onlyDangerous = create(AgentSchema, {
    id: "custom",
    permissions: [{ id: "dangerous", label: "Dangerous", risk: PermissionRisk.FULL }],
  });
  expect(resolveUnifiedPermission(onlyDangerous, "full")).toBeUndefined();
  expect(resolveUnifiedPermission(onlyDangerous, "dangerous")).toBe("dangerous");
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
});
