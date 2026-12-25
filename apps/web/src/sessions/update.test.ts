import { create } from "@bufbuild/protobuf";
import { Failure } from "@openvandra/keywire/state";
import { UpdateFailureReason, UpdateSchema, UpdateState } from "@vandra/app";
import { expect, it } from "vitest";
import {
  forceable,
  installationUnconfirmed,
  statusShown,
  updateEach,
  updateFailure,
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
    if (key === "b") throw new Failure("unavailable", "lost");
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

it("keeps saying why the release offered is not installed, and no other's failure", () => {
  const lastFailure = {
    version: "1.1.0",
    reason: UpdateFailureReason.CRASHED,
    detail: "crashed",
    required: true,
  };
  // A later check found it again and left the Node idle.
  const failed = update({ available: "1.1.0", availableRefused: true, lastFailure });
  expect(updateStatus(failed, String).tone).toBe("destructive");
  expect(statusShown(failed, true, false)).toBe(true);
  // A check that then fails is told, not hidden by it.
  const unreachable = update({
    available: "1.1.0",
    state: UpdateState.ERROR,
    error: "timed out",
    lastFailure,
  });
  expect(updateStatus(unreachable, String).text).toBe("timed out");
  // A reason newer than this client is told in the Node's words.
  const unknown = { ...lastFailure, reason: 99 as UpdateFailureReason, detail: "of its own" };
  expect(updateFailure(update({ available: "1.1.0", lastFailure: unknown }))).toContain(
    "of its own",
  );
  expect(updateFailure(update({ available: "1.2.0", lastFailure }))).toBeUndefined();
});

it("distinguishes missing installation acknowledgements from explicit rejection", async () => {
  const result = await updateEach(["slow", "denied", "ok"], async (key) => {
    if (key === "slow") throw new DOMException("deadline", "TimeoutError");
    if (key === "denied") throw new Failure("unavailable", "denied");
  });
  expect([...result.uncertain.keys()]).toEqual(["slow"]);
  expect([...result.failed.keys()]).toEqual(["denied"]);
  expect(result.uncertain.get("slow")).not.toContain("Not done");
});

it("lets authoritative installation state supersede an unknown acknowledgement", () => {
  expect(installationUnconfirmed(undefined)).toBe(true);
  expect(installationUnconfirmed(update({ available: "1.1.0" }))).toBe(true);
  for (const state of [UpdateState.DOWNLOADING, UpdateState.READY, UpdateState.ERROR])
    expect(installationUnconfirmed(update({ available: "1.1.0", state }))).toBe(false);
  expect(installationUnconfirmed(update({ version: "1.1.0" }))).toBe(false);
});

it("keeps unconfirmed state until the Node changes from pre-click failure or error state", () => {
  const oldFailure = {
    version: "1.1.0",
    reason: UpdateFailureReason.CRASHED,
    detail: "crashed",
    failedMs: 1000n,
    refused: true,
  };
  const idleWithFailure = update({
    available: "1.1.0",
    availableRefused: true,
    lastFailure: oldFailure,
  });
  expect(installationUnconfirmed(idleWithFailure, idleWithFailure)).toBe(true);
  expect(
    installationUnconfirmed(
      update({
        available: "1.1.0",
        availableRefused: true,
        lastFailure: { ...oldFailure, failedMs: 2000n },
      }),
      idleWithFailure,
    ),
  ).toBe(false);
  expect(
    installationUnconfirmed(
      update({
        available: "1.1.0",
        state: UpdateState.ERROR,
        error: "crashed",
        availableRefused: true,
        lastFailure: oldFailure,
      }),
      idleWithFailure,
    ),
  ).toBe(false);

  const errorWithFailure = update({
    available: "1.1.0",
    state: UpdateState.ERROR,
    error: "1.1.0 did not pass its trial start: crashed",
    availableRefused: true,
    lastFailure: oldFailure,
  });
  expect(installationUnconfirmed(errorWithFailure, errorWithFailure)).toBe(true);
  expect(
    installationUnconfirmed(
      update({
        available: "1.1.0",
        state: UpdateState.ERROR,
        error: "1.1.0 did not pass its trial start: crashed",
        availableRefused: true,
        lastFailure: { ...oldFailure, failedMs: 2000n },
      }),
      errorWithFailure,
    ),
  ).toBe(false);
  expect(
    installationUnconfirmed(
      update({
        available: "1.1.0",
        state: UpdateState.ERROR,
        error: "different failure",
        availableRefused: true,
        lastFailure: oldFailure,
      }),
      errorWithFailure,
    ),
  ).toBe(false);
  expect(
    installationUnconfirmed(
      update({
        available: "1.1.0",
        state: UpdateState.DOWNLOADING,
        availableRefused: true,
        lastFailure: oldFailure,
      }),
      errorWithFailure,
    ),
  ).toBe(false);

  const errorOnly = update({
    available: "1.1.0",
    state: UpdateState.ERROR,
    error: "dial timeout",
  });
  expect(installationUnconfirmed(errorOnly, errorOnly)).toBe(true);
  expect(
    installationUnconfirmed(
      update({ available: "1.1.0", state: UpdateState.ERROR, error: "503" }),
      errorOnly,
    ),
  ).toBe(false);
  expect(installationUnconfirmed(update({ available: "1.1.0" }), errorOnly)).toBe(false);
});
