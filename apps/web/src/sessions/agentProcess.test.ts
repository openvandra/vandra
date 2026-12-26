import { create, toBinary } from "@bufbuild/protobuf";
import type { Row } from "@openvandra/keywire/state";
import { AgentProcessSchema } from "@vandra/app";
import { expect, test } from "vitest";
import { heaviestFirst, memoryText, runningElsewhere } from "./agentProcess.ts";

const row = (id: string, rss: bigint, footprintBytes?: bigint): Row => ({
  id,
  version: 1n,
  deleted: false,
  data: toBinary(
    AgentProcessSchema,
    create(AgentProcessSchema, {
      rssBytes: rss,
      ...(footprintBytes !== undefined ? { footprintBytes } : {}),
      startedMs: 1n,
    }),
  ),
});

test("the heaviest processes come first, past the range of a number", () => {
  const big = 2n ** 60n;
  const got = heaviestFirst([row("a", 10n), row("b", big + 1n), row("c", big)]);
  expect(got.map((r) => r.session)).toEqual(["b", "c", "a"]);
});

test("memory is in megabytes below a gigabyte, then in gigabytes", () => {
  expect(memoryText(300n * 2n ** 20n, "en")).toBe("300 MB");
  expect(memoryText(1536n * 2n ** 20n, "en")).toBe("1.5 GB");
});

test("a process still on another provider than chosen says which it runs with", () => {
  const old = create(AgentProcessSchema, { provider: "pro-e2", carries: true });
  expect(runningElsewhere(old, "py")).toEqual({ running: "pro-e2", carries: true });
  expect(runningElsewhere(create(AgentProcessSchema, { provider: "" }), "py")?.running).toBe("");
  expect(runningElsewhere(create(AgentProcessSchema, { provider: "py" }), "py")).toBeUndefined();
  expect(runningElsewhere(create(AgentProcessSchema, {}), "py")).toBeUndefined();
  expect(runningElsewhere(undefined, "py")).toBeUndefined();
  // Agents without process.provider (Codex, ACP) fall back to the running turn's provider.
  expect(runningElsewhere(undefined, "py", "")).toEqual({ running: "", carries: false });
  expect(runningElsewhere(create(AgentProcessSchema, {}), "", "pro-e2")).toEqual({
    running: "pro-e2",
    carries: false,
  });
  expect(runningElsewhere(undefined, "py", "py")).toBeUndefined();
  // An explicit process provider takes precedence over the turn fallback.
  expect(runningElsewhere(old, "py", "py")).toEqual({ running: "pro-e2", carries: true });
});

test("tree footprint takes precedence over RSS when available", () => {
  const got = heaviestFirst([row("rss", 20n), row("compressed", 5n, 30n), row("small", 40n, 0n)]);
  expect(got.map((r) => r.session)).toEqual(["compressed", "rss", "small"]);
});
