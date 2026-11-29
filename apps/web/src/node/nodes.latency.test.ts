import { expect, it, vi } from "vitest";
import { Latency } from "./latency.ts";

it("publishes changed measurements and drops removed Nodes", () => {
  const latency = new Latency();
  const listener = vi.fn();
  latency.subscribe(listener);
  latency.set(new Map([["node", 42]]));
  latency.set(new Map([["node", 42]]));
  expect(listener).toHaveBeenCalledOnce();
  expect(latency.rtt("node")).toBe(42);
  latency.set(new Map());
  expect(latency.rtt("node")).toBe(0);
  expect(listener).toHaveBeenCalledTimes(2);
});
