import { create } from "@bufbuild/protobuf";
import { AgentOperationSchema, AgentPhase } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { operationsEnded } from "./updateAll.ts";

const op = (id: string, phase: AgentPhase) => create(AgentOperationSchema, { id, phase });

describe("operationsEnded", () => {
  it("waits for each operation asked until the Node says it ended, however", () => {
    // Asked but not in the Node's rows yet.
    expect(operationsEnded(["a"], [])).toBe(false);
    expect(
      operationsEnded(["a", "b"], [op("a", AgentPhase.FAILED), op("b", AgentPhase.VERIFYING)]),
    ).toBe(false);
    expect(
      operationsEnded(["a", "b"], [op("a", AgentPhase.INTERRUPTED), op("b", AgentPhase.SUCCEEDED)]),
    ).toBe(true);
  });
});
