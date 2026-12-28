import { create } from "@bufbuild/protobuf";
import { AgentSchema } from "@vandra/app";
import { afterEach, expect, it, vi } from "vitest";
import { applyDraftPick, draftChoices } from "./draftChoices.ts";
import { readDraftPick, rememberDraftPick } from "./draftPick.ts";

afterEach(() => vi.unstubAllGlobals());

function stubStorage() {
  const stored = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => stored.set(key, value),
  });
  return stored;
}

it("keeps a draft's pick for each Node, with when it was made", () => {
  stubStorage();
  const before = Date.now();
  rememberDraftPick("node-a", { agent: "pi", provider: "relay", model: "typed-model" });
  const read = readDraftPick("node-a");
  expect(read.pick).toEqual({ agent: "pi", provider: "relay", model: "typed-model" });
  expect(read.ms).toBeGreaterThanOrEqual(before);
  expect(readDraftPick("node-b")).toEqual({ pick: {}, ms: 0 });
});

it.each(["invalid", "[]", '{"agent":"pi"}', '{"agent":42,"ms":1}'])(
  "ignores a malformed pick: %s",
  (value) => {
    vi.stubGlobal("localStorage", { getItem: () => value });
    expect(readDraftPick("node-a").pick).toEqual({});
  },
);

it("does not pin an inherited default permission on model change, while retaining an explicit permission pick", () => {
  stubStorage();
  const agents = [
    create(AgentSchema, {
      id: "claude",
      permissions: [{ id: "default", default: true }, { id: "dangerous" }],
      models: [{ id: "" }, { id: "fast" }],
    }),
    create(AgentSchema, {
      id: "codex",
      permissions: [{ id: "default", default: true }, { id: "dangerous" }],
      models: [{ id: "" }, { id: "fast" }],
    }),
  ];

  // Case 1: Dangerous is inherited from Settings; selecting only a model must not persist permission.
  const afterModel = applyDraftPick(agents, [], [], {}, [["model", "fast"]], {
    claude: "dangerous",
  });
  expect(afterModel.permission).toBeUndefined();
  rememberDraftPick("node-a", afterModel);

  // Lowering the agent default in Settings takes effect after reload.
  const restored = readDraftPick("node-a").pick;
  expect(draftChoices(agents, [], [], restored, false, { claude: "default" })).toMatchObject({
    agent: "claude",
    model: "fast",
    permission: "default",
  });

  // Case 2: Explicitly picking Dangerous persists it and keeps it across model changes.
  const afterPerm = applyDraftPick(agents, [], [], restored, [["permission", "dangerous"]], {
    claude: "default",
  });
  rememberDraftPick("node-a", afterPerm);
  const afterSecondModel = applyDraftPick(
    agents,
    [],
    [],
    readDraftPick("node-a").pick,
    [["model", ""]],
    { claude: "default" },
  );
  rememberDraftPick("node-a", afterSecondModel);
  expect(
    draftChoices(agents, [], [], readDraftPick("node-a").pick, false, { claude: "default" }),
  ).toMatchObject({
    agent: "claude",
    model: "",
    permission: "dangerous",
  });

  // Switching agent clears the explicit permission override so the new agent follows its default.
  const afterAgent = applyDraftPick(
    agents,
    [],
    [],
    readDraftPick("node-a").pick,
    [["agent", "codex"]],
    { codex: "default" },
  );
  expect(afterAgent.permission).toBeUndefined();

  // When a saved draft's agent is no longer offered, editing another field on
  // the replacement agent must not carry over the removed agent's explicit permission.
  const afterRemovedAgentModel = applyDraftPick(
    [agents[1]!],
    [],
    [],
    { agent: "claude", permission: "dangerous" },
    [["model", "fast"]],
    { codex: "default" },
  );
  expect(afterRemovedAgentModel).toMatchObject({ agent: "codex", model: "fast" });
  expect(afterRemovedAgentModel.permission).toBeUndefined();
});
