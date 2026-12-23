import { create } from "@bufbuild/protobuf";
import { TurnViaSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { viaName } from "./turnVia.ts";

const here = { node: "n1", agent: "codex" };
const machines = [
  { node: "n1", name: "mac-a", agents: [{ id: "claude", name: "Claude Code" }] },
  {
    node: "n2",
    name: "linux-b",
    agents: [{ id: "claude", name: "Claude Code" }],
    providers: [{ id: "acct", name: "Work account" }],
  },
];

describe("viaName", () => {
  it("names nothing for a turn sent from the conversation's own agent", () => {
    expect(viaName(undefined, here, machines)).toBeUndefined();
    expect(
      viaName(create(TurnViaSchema, { node: "n1", agent: "codex" }), here, machines),
    ).toBeUndefined();
  });

  it("names another machine, its agent and the provider it used", () => {
    expect(
      viaName(
        create(TurnViaSchema, { node: "n2", agent: "claude", provider: "acct" }),
        here,
        machines,
      ),
    ).toMatchObject({
      short: "linux-b · Claude Code",
      full: "linux-b · Claude Code · Work account",
    });
    expect(
      viaName(create(TurnViaSchema, { node: "n2", agent: "codex" }), here, machines),
    ).toMatchObject({
      short: "linux-b",
      full: "linux-b · codex",
    });
  });

  it("names another agent of this machine without the machine", () => {
    expect(
      viaName(create(TurnViaSchema, { node: "n1", agent: "claude" }), here, machines),
    ).toMatchObject({
      short: "Claude Code",
      full: "mac-a · Claude Code",
    });
  });

  it("conceals machine and account identifiers without hiding the route's agent", () => {
    const labels = viaName(
      create(TurnViaSchema, { node: "n2", agent: "claude", provider: "acct" }),
      here,
      [{ ...machines[1]!, providers: [{ id: "acct", name: "demo@example.test" }] }],
    );
    expect(labels?.masked).toEqual({ short: "*** · Claude Code", full: "*** · Claude Code · ***" });
    expect(labels?.full).toBe("linux-b · Claude Code · demo@example.test");
    const local = viaName(create(TurnViaSchema, { node: "n1", agent: "claude" }), here, machines);
    expect(local?.masked).toEqual({ short: "Claude Code", full: "*** · Claude Code" });
  });

  it("still says a machine has gone from the Network", () => {
    const gone = viaName(create(TurnViaSchema, { node: "n9", agent: "claude" }), here, machines);
    expect(gone?.short).toBe("Another machine · claude");
  });

  it("names an Exit by its own name, as it is no machine of the Network", () => {
    const exit = create(TurnViaSchema, {
      node: "x1",
      agent: "claude",
      exitId: "e1",
      exitName: "lender-mini",
    });
    const labels = viaName(exit, here, machines);
    expect(labels?.short).toBe("lender-mini · claude");
    expect(labels?.masked.short).toBe("*** · claude");
  });
});
