import { Failure } from "@bowl42/keywire/state";
import { create } from "@bufbuild/protobuf";
import { UpdateSchema, UpdateState } from "@vandra/app";
import { expect, it } from "vitest";
import {
  forceable,
  statusShown,
  updateEach,
  updateOffered,
  updateOrder,
  updateStatus,
} from "./update.ts";

const update = (fields: Parameters<typeof create<typeof UpdateSchema>>[1]) =>
  create(UpdateSchema, { version: "1.0.0", state: UpdateState.IDLE, ...fields });

it("offers a release only when the Node can install it and is not already", () => {
  expect(updateOffered(update({ available: "1.1.0" }))).toBe(true);
  expect(updateOffered(update({}))).toBe(false);
  expect(updateOffered(update({ available: "1.1.0", unsupported: "not in the app" }))).toBe(false);
  for (const state of [UpdateState.DOWNLOADING, UpdateState.READY, UpdateState.CHECKING])
    expect(updateOffered(update({ available: "1.1.0", state }))).toBe(false);
  expect(updateOffered(undefined)).toBe(false);
});

it("says a failure as the Node told it", () => {
  const status = updateStatus(update({ state: UpdateState.ERROR, error: "signature" }), String);
  expect(status).toMatchObject({ text: "signature", tone: "destructive" });
});

it("lets only a refusal for agents at work be overridden", () => {
  expect(forceable(new Failure("running", "turns"))).toBe(true);
  expect(forceable(new Failure("installing", "agents"))).toBe(true);
  expect(forceable(new Failure("unavailable", "none"))).toBe(false);
  expect(forceable(new Error("lost"))).toBe(false);
});

it("updates the Node it goes through last, and the others past one that refuses", async () => {
  const order = updateOrder(["entry", "a", "b", "c"], (key) => key === "entry");
  expect(order).toEqual(["a", "b", "c", "entry"]);
  const asked: string[] = [];
  const { running, failed } = await updateEach(order, async (key) => {
    asked.push(key);
    if (key === "a") throw new Failure("running", "turns");
    if (key === "b") throw new Error("lost");
  });
  expect(asked).toEqual(order);
  expect(running).toEqual(["a"]);
  expect([...failed.keys()]).toEqual(["b"]);
});

it("fails a forced update the Node still refuses, rather than asking again", async () => {
  const { running, failed } = await updateEach(
    ["a"],
    async () => {
      throw new Failure("installing", "agents");
    },
    true,
  );
  expect(running).toEqual([]);
  expect([...failed.keys()]).toEqual(["a"]);
});

it("shows a check asked here that failed, even with a release found before", () => {
  const failed = (available: string) =>
    update({ available, state: UpdateState.ERROR, error: "timed out" });
  // The rail: a failure the Node keeps with the release it had found.
  expect(statusShown(failed("1.1.0"), true, true)).toBe(true);
  expect(statusShown(failed(""), true, true)).toBe(true);
  expect(statusShown(update({ state: UpdateState.CHECKING }), true, true)).toBe(true);
  // Checked again and found: the release to install is said instead.
  expect(statusShown(update({ available: "1.1.0" }), true, true)).toBe(false);
  // Not asked here, an offer stays an offer.
  expect(statusShown(failed("1.1.0"), true, false)).toBe(false);
});
