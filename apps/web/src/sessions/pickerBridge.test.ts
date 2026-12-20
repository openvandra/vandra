import { create } from "@bufbuild/protobuf";
import { ModelSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { bridgePicks } from "./pickerBridge.ts";

const offer = create(ModelSchema, { id: "pro", efforts: [{ id: "high" }] });
const pick = { agent: "runner", model: "pro", offer, effort: "" };

it("keeps the latest bridge when replies arrive out of order", async () => {
  const picks = bridgePicks();
  const first = Promise.withResolvers<string>();
  const old = picks.open(first.promise, { ...pick, model: "old" });
  const next = await picks.open(Promise.resolve("new"), pick);
  first.resolve("old");
  expect(await old).toBeUndefined();
  expect(next?.take()?.choice).toEqual({ provider: "new", model: "pro", effort: "" });
  expect(next?.take()).toBeUndefined();
});

it("lets a local pick supersede a bridge even while waiting for the provider mirror", async () => {
  const picks = bridgePicks();
  const opened = await picks.open(Promise.resolve("bridge"), pick);
  picks.clear();
  expect(opened?.take()).toBeUndefined();
  expect(picks.adjust("high")).toBe(false);
});

it("applies effort edits to the pending model only when it offers that level", async () => {
  const picks = bridgePicks();
  const opening = picks.open(Promise.resolve("bridge"), pick);
  expect(picks.adjust("high")).toBe(true);
  expect((await opening)?.take()?.choice.effort).toBe("high");
  const opened = await picks.open(Promise.resolve("bridge"), { ...pick, effort: "high" });
  expect(picks.adjust("unsupported")).toBe(true);
  expect(opened?.take()?.choice.effort).toBe("");
});

it("reports an active failure but drops errors for superseded choices", async () => {
  const picks = bridgePicks();
  const old = picks.open(Promise.reject(new Error("obsolete")), pick);
  const latest = picks.open(Promise.reject(new Error("unavailable")), pick);
  expect(await old).toBeUndefined();
  await expect(latest).rejects.toThrow("unavailable");
  expect(picks.adjust("high")).toBe(false);
});
