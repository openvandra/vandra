import { create } from "@bufbuild/protobuf";
import {
  AgentAction,
  AgentAvailability,
  AgentConfigSchema,
  AgentInstallationSchema,
  AgentInstallationsSchema,
  AgentOperationSchema,
  AgentPhase,
  AgentRecipeSchema,
  AgentSchema,
  AgentState,
  InstallMethod,
} from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  addable,
  agentCapabilities,
  argLines,
  customAgentId,
  type MachineAgentsInput,
  machineAgents,
} from "./machineAgents.ts";

const recipe = create(AgentRecipeSchema, {
  id: "alpha",
  name: "Alpha",
  methods: [{ method: InstallMethod.NPM, package: "alpha", userPrefix: true }],
});
const config = (over: Partial<{ removed: boolean; enabled: boolean }> = {}) =>
  create(AgentConfigSchema, {
    id: "alpha",
    source: { case: "recipe", value: "alpha" },
    enabled: true,
    revision: 3n,
    ...over,
  });
const installed = (over: { newer?: boolean; updatable?: boolean } = {}) =>
  create(AgentInstallationsSchema, {
    candidates: [
      create(AgentInstallationSchema, {
        id: "aaaaaaaaaaaaaaaa",
        path: "/opt/alpha",
        method: InstallMethod.NPM,
        writable: true,
        updatable: over.updatable ?? true,
        availability: AgentAvailability.AVAILABLE,
        version: "1.0.0",
        latest: {
          version: "1.1.0",
          ...(over.newer === undefined ? {} : { newer: over.newer }),
        },
      }),
    ],
  });
const running = create(AgentSchema, { id: "alpha", state: AgentState.READY });

const input = (over: Partial<MachineAgentsInput> = {}): MachineAgentsInput => ({
  catalog: [recipe],
  configs: [config()],
  installations: new Map([["alpha", installed()]]),
  operations: [],
  agents: [running],
  ...over,
});

describe("machineAgents", () => {
  it("shows no removed agent, and offers it to add again", () => {
    const configs = [config({ removed: true })];
    expect(machineAgents(input({ configs }))).toEqual([]);
    expect(addable([recipe], configs).map((r) => r.agentId)).toEqual(["alpha"]);
    expect(addable([recipe], [config()])).toEqual([]);
  });

  it("adds a recipe without taking over a removed custom agent's sessions", () => {
    const custom = create(AgentConfigSchema, {
      id: "alpha",
      source: { case: "custom", value: { executable: "/opt/local" } },
      removed: true,
    });
    const [option] = addable([recipe], [custom]);
    expect(option).toMatchObject({ id: "alpha", name: "Alpha", agentId: "alpha-2" });

    const added = config();
    added.id = option!.agentId;
    expect(addable([recipe], [custom, added])).toEqual([]);
    added.removed = true;
    expect(addable([recipe], [custom, added])[0]?.agentId).toBe(added.id);
  });

  it("offers an update only where the Node says it is newer and can update it in place", () => {
    const line = (o: { newer?: boolean; updatable?: boolean }) =>
      machineAgents(input({ installations: new Map([["alpha", installed(o)]]) }))[0]!;
    expect(line({ newer: true }).action).toEqual({
      kind: "update",
      installation: "aaaaaaaaaaaaaaaa",
    });
    // Versions the Node could not compare are not called older.
    expect(line({}).action).toBeUndefined();
    expect(line({}).latest).toBeUndefined();
    // As one that updates itself.
    expect(line({ newer: true, updatable: false }).action).toBeUndefined();
  });

  it("says why an update is not offered or failed, as the Node says it", () => {
    const one = (
      over: Record<string, unknown>,
      operations: MachineAgentsInput["operations"] = [],
    ) =>
      machineAgents(
        input({
          installations: new Map([
            [
              "alpha",
              create(AgentInstallationsSchema, {
                candidates: [
                  create(AgentInstallationSchema, {
                    id: "aaaaaaaaaaaaaaaa",
                    method: InstallMethod.NPM,
                    availability: AgentAvailability.AVAILABLE,
                    version: "1.0.0",
                    ...over,
                  }),
                ],
              }),
            ],
          ]),
          operations,
        }),
      )[0]!;
    const blocked = one({
      latest: { version: "1.1.0", newer: true },
      updateProblem: "it is installed where this Node's user cannot write",
    });
    expect(blocked.action).toBeUndefined();
    expect(blocked.note).toContain("it is installed where this Node's user cannot write");
    const unchecked = one({ latest: { problem: "registry.npmjs.org did not answer" } });
    expect(unchecked.note).toContain("registry.npmjs.org did not answer");
    expect(unchecked.latest).toBeUndefined();
    const failed = create(AgentOperationSchema, {
      id: "op",
      agent: "alpha",
      action: AgentAction.UPDATE,
      phase: AgentPhase.FAILED,
      createdMs: 1n,
      error: { code: "exited", message: "exit status 1: npm error code ETARGET" },
    });
    const updatable = { updatable: true, latest: { version: "1.1.0", newer: true } };
    expect(one(updatable, [failed]).note).toBe("exit status 1: npm error code ETARGET");
    // Once nothing newer is offered, an old failure is not said.
    expect(one({ latest: { version: "1.0.0", newer: false } }, [failed]).note).toBe("");
  });

  it("keeps signing in reachable beside an update", () => {
    const signedOut = create(AgentSchema, {
      id: "alpha",
      state: AgentState.SIGNED_OUT,
      signIn: true,
    });
    const both = (o: { updatable: boolean }) =>
      machineAgents(
        input({
          installations: new Map([["alpha", installed({ newer: true, ...o })]]),
          agents: [signedOut],
        }),
      )[0]!;
    expect(both({ updatable: true }).action?.kind).toBe("update");
    expect(both({ updatable: true }).signIn).toBe(true);
    expect(both({ updatable: false }).action?.kind).toBe("signIn");
  });

  it("words an operation whose phase, or its queue head's, is from a newer Node", () => {
    const newer = 99 as AgentPhase;
    for (const op of [
      { phase: newer },
      { phase: AgentPhase.WAITING, wait: { operation: "op", phase: newer } },
    ]) {
      const operations = [create(AgentOperationSchema, { id: "op", agent: "alpha", ...op })];
      const [line] = machineAgents(input({ operations }));
      expect(line?.status).toMatchObject({ label: "Waiting", busy: true });
    }
  });

  it("offers to cancel an operation only while it waits or runs", () => {
    const op = (phase: AgentPhase) =>
      create(AgentOperationSchema, { id: "op", agent: "alpha", phase, createdMs: 1n });
    expect(machineAgents(input({ operations: [op(AgentPhase.RUNNING)] }))[0]!.action).toEqual({
      kind: "cancel",
      operation: "op",
    });
    const verifying = machineAgents(input({ operations: [op(AgentPhase.VERIFYING)] }))[0]!;
    expect(verifying.action).toBeUndefined();
    expect(verifying.status.busy).toBe(true);
    const done = machineAgents(input({ operations: [op(AgentPhase.SUCCEEDED)] }))[0]!;
    expect(done.operation).toBeUndefined();
    expect(done.status.busy).toBe(false);
  });

  it("installs for this user once the usual place was not writable", () => {
    const failed = create(AgentOperationSchema, {
      id: "op",
      agent: "alpha",
      action: AgentAction.INSTALL,
      phase: AgentPhase.FAILED,
      createdMs: 1n,
      error: { code: "prefix_not_writable", message: "not writable" },
    });
    const missing = create(AgentInstallationsSchema, { problem: "it is not installed" });
    const line = machineAgents(
      input({ installations: new Map([["alpha", missing]]), agents: [], operations: [failed] }),
    )[0]!;
    expect(line.action).toEqual({ kind: "install", method: InstallMethod.NPM, userPrefix: true });
    expect(line.status.tone).toBe("destructive");
  });
});

describe("customAgentId", () => {
  it("takes no id in use and keeps to the Node's form", () => {
    const id = customAgentId("2 Local ACP!", ["local-acp"]);
    expect(id).toBe("local-acp-2");
    expect(customAgentId("Ω", [])).toMatch(/^[a-z][a-z0-9-]{0,31}$/);
    expect(customAgentId("x".repeat(80), [])).toMatch(/^[a-z][a-z0-9-]{0,31}$/);
  });
});

describe("argLines", () => {
  it("passes each line as one argument, as it is", () => {
    expect(argLines("--model\nmy model\n  --dir=C:\\a b\n\n'quoted'\r\n")).toEqual([
      "--model",
      "my model",
      "  --dir=C:\\a b",
      "'quoted'",
    ]);
    expect(argLines("")).toEqual([]);
  });
});

describe("agentCapabilities", () => {
  it("reflects per-Node capability flags and omits terminal-only agents", () => {
    expect(agentCapabilities(undefined)).toEqual([]);
    expect(agentCapabilities(create(AgentSchema, { terminal: true, steer: true }))).toEqual([]);
    const caps = agentCapabilities(
      create(AgentSchema, {
        steer: true,
        fork: false,
        compact: true,
        compactInstructions: false,
        livePermission: true,
      }),
    );
    expect(Object.fromEntries(caps.map((c) => [c.id, c.supported]))).toMatchObject({
      steer: true,
      fork: false,
      compact: true,
      compactInstructions: false,
      livePermission: true,
    });
  });
});
