import { expect, open, test } from "nsh/test";

async function probe(mode: string) {
  const app = await open("./PreviewGuardProbe.tsx", {
    platform: "macos",
    width: 900,
    height: 600,
    storage: { mode },
  });
  await app.waitFor("id:pictures");
  let step = 0;
  async function sample(id = "sample") {
    step++;
    await app.press(`id:${id}`);
    const data = () => JSON.parse(app.storage().sample || "{}");
    await app.waitUntil(() => data().step === step);
    return data();
  }
  return { app, sample };
}

test("queued and loading rows stay pending without renewing view deadlines", async () => {
  const { app, sample } = await probe("slow");
  const initial = await sample();
  // Native margin callbacks can visit the rows in either direction.
  expect(initial.reading).toBe(2);
  expect(initial.queued).toBe(3);
  const first = await sample("advance");
  expect(Object.values(first.states)).toEqual(Array(5).fill("pending"));
  expect(first.bindings).toBe(initial.bindings);
  expect(first.checks).toBe(initial.checks);
  const second = await sample("advance");
  for (const id of initial.opened) expect(second.states[id]).toBe("done");
  expect(Object.values(second.states).filter((state) => state === "pending")).toHaveLength(3);
  await sample("advance");
  const last = await sample("advance");
  expect(last.checks).toBe(initial.checks);
  expect(last.opened.sort()).toEqual(["a", "b", "c", "d", "e"]);
  expect(Object.values(last.states)).toEqual(Array(5).fill("done"));
  await app.press("id:hide");
  expect((await sample()).timers).toBe(0);
});

test("a recovered pair survives a sibling failure and cache pressure until it leaves", async () => {
  const { app, sample } = await probe("recover");
  expect((await sample()).loaded).toBeGreaterThan(8);
  await sample("renew");
  const started = await sample("advance");
  expect(started.states.bad).toBe("error");
  expect(started.retryable).toEqual(["bad"]);
  expect(started.states.kept).toBe("pending");
  await sample("advance");
  const held = await sample("minute");
  expect(held.states.kept).toBe("done");
  expect(held.opened.filter((id: string) => id === "kept")).toHaveLength(1);
  expect(held.watchers).toBe(3);
  await app.scroll("id:pictures", 1600);
  await app.waitUntil(() => app.count("id:pictures") > 0);
  expect((await sample()).watchers).toBe(2);
});

test("a missing registration keeps a retry action even after another missed press", async () => {
  const { app, sample } = await probe("missing");
  await sample("renew");
  expect((await sample("advance")).states.lost).toBe("error");
  await app.press("id:retry");
  const again = await sample();
  expect(again.states.lost).toBe("error");
  expect(again.retryable).toEqual(["lost"]);
  expect(again.opened).toEqual([]);
});

test("offline rows wait for reconnection and unmount clears outstanding checks", async () => {
  const { app, sample } = await probe("offline");
  const offline = await sample("minute");
  expect(offline.opened).toEqual([]);
  expect(offline.timers).toBe(0);
  expect(Object.values(offline.states)).toEqual(Array(5).fill("pending"));
  await app.press("id:online");
  const connected = await sample("advance");
  expect(connected.opened).toHaveLength(2);
  expect(Object.values(connected.states)).toEqual(Array(5).fill("pending"));
  await app.press("id:hide");
  const hidden = await sample("minute");
  expect(hidden.watchers).toBe(0);
  expect(hidden.timers).toBe(0);
  expect(hidden.opened).toEqual(connected.opened);
  expect(hidden.loaded).toBe(2);
});

test("a lost queue registration starts a fresh check", async () => {
  const { app, sample } = await probe("slow");
  const first = await sample("advance");
  expect(first.queued).toBe(3);
  await app.press("id:drop");
  const restarted = await sample();
  expect(restarted.checks).toBeGreaterThan(first.checks);
  const next = await sample("advance");
  expect(next.opened).toEqual(first.opened);
  for (const id of first.opened) expect(next.states[id]).toBe("done");
  expect(Object.values(next.states).filter((state) => state === "error")).toHaveLength(3);
});

test("removing registered images restarts the guard for loading and queued items", async () => {
  const { app, sample } = await probe("slow");
  const busy = await sample("advance");
  expect(busy.reading).toBe(2);
  expect(busy.queued).toBe(3);
  await app.press("id:remove");
  const waiting = await sample("renew");
  expect(waiting.reading).toBe(0);
  expect(waiting.queued).toBe(0);
  expect(waiting.checks).toBeGreaterThan(busy.checks);
  expect(waiting.retryable).toEqual([]);
  const failed = await sample("advance");
  expect(failed.retryable.sort()).toEqual(["a", "b", "c", "d", "e"]);
  expect(failed.timers).toBe(0);
  expect((await sample("minute")).checks).toBe(failed.checks);
});
