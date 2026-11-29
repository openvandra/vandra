import { expect, it } from "vitest";
import type { AgentTurnPart } from "@/components/agent-turn";
import { timedSteers } from "./steerTimes.ts";

const steer = (id: string): AgentTurnPart => ({ type: "steer", id, content: id });
const said = (id: string): AgentTurnPart => ({ type: "content", id, content: id });

it("gives each piece of a steered turn its own time, none while it goes on", () => {
  const parts = [said("a"), steer("s1"), said("b"), steer("s2"), said("c")];
  const at = new Map([
    ["s1", 65_000],
    ["s2", 105_000],
  ]);
  const times = (ended: number | undefined) =>
    timedSteers(parts, at, 0, ended)
      .filter((p) => p.type === "steer")
      .map((p) => p.type === "steer" && [p.startedAt, p.before, p.duration]);
  // Over: before the first steer, between them, and after the last.
  expect(times(117_000)).toEqual([
    [65_000, "1m 5s", "40s"],
    [105_000, "40s", "12s"],
  ]);
  // Still running: the last piece has no length yet.
  expect(times(undefined)).toEqual([
    [65_000, "1m 5s", "40s"],
    [105_000, "40s", undefined],
  ]);
  // A steer of unknown time says none, rather than a wrong one.
  expect(
    timedSteers(parts, new Map([["s2", 105_000]]), 0, 117_000)
      .filter((p) => p.type === "steer")
      .map((p) => p.type === "steer" && [p.startedAt, p.before, p.duration]),
  ).toEqual([
    [undefined, undefined, undefined],
    [105_000, undefined, "12s"],
  ]);
});
