import { expect, open, test } from "nsh/test";

type Clock = {
  at: number;
  /** The same on the machine's clock, for what its process list says. */
  wall: number;
  /** Of a hundred, how much of the time a beat was late: a quarter with nothing to do. */
  busy: number;
  busyMs?: number;
  /** The longest it answered nothing, in milliseconds. */
  longest: number;
  late: number[];
  connected: number;
  offline: { nodes: number; error: string };
  start?: number;
  switch?: number;
  switchWallStart?: number;
  switchWallEnd?: number;
  switchBusyMs?: number;
  switchDecodes?: number;
  clickToDisplay?: number;
  open?: number;
};

const second = 1000;
const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

// Machines with thousands of conversations, whose agents are at work: what is
// pressed is answered, and another machine is there, in good time. It is told
// how long each took, whether that is good enough or not.
test("machines with thousands of conversations answer while their agents work", async () => {
  const app = await open("../LargeNodesProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
  });
  let before = 0;
  const read = async (name: string): Promise<Clock> => {
    await app.keyboard.press("mod+shift+2");
    await app.waitUntil(() => JSON.parse(app.storage().clock ?? '{"at":0}').at > before, {
      timeout: 60 * second,
    });
    const clock = JSON.parse(app.storage().clock) as Clock;
    before = clock.at;
    console.log(`LARGE_NODES ${name} ${JSON.stringify(clock)}`);
    return clock;
  };
  const measure = async (name: string, step: () => Promise<unknown>) => {
    await app.keyboard.press("mod+shift+1");
    const wallStart = Date.now();
    const from = performance.now();
    await step();
    const took = Math.round(performance.now() - from);
    const wallEnd = Date.now();
    console.log(`LARGE_NODES ${name} took ${took} wall=${wallStart}..${wallEnd}`);
    const clock = await read(name);
    clock.clickToDisplay = took;
    return clock;
  };
  const got = (name: string) => () => !!app.storage()[name];
  const results: Record<string, Clock> = {};
  await app.waitUntil(got("started"), { timeout: 120 * second });
  await pause(3 * second);
  results.start = await read("start");
  results.quiet = await measure("quiet", () => pause(4 * second));
  // Without the beat that measures, for the machine's process list to tell.
  await app.keyboard.press("mod+shift+5");
  await pause(second);
  await pause(4 * second);
  console.log(`LARGE_NODES still took ${4 * second}`);
  console.log(`LARGE_NODES still ${JSON.stringify({ wall: Date.now() })}`);
  await app.keyboard.press("mod+shift+5");
  await app.keyboard.press("mod+shift+3");
  results.home = await measure("home", () => pause(6 * second));
  const conversation = "id:sidebar-row:0abcdefghijklmnopqrs000000 >> role:button >> nth=0";
  results.open = await measure("open", async () => {
    await app.press(conversation);
    await app.waitUntil(got("opened"), { timeout: 60 * second });
  });
  results.conversation = await measure("conversation", () => pause(6 * second));
  results.project = await measure("project", async () => {
    await app.press("id:sidebar-row:/work/sam/code/m0/app-000 >> role:button >> nth=0");
    await pause(6 * second);
  });
  await app.press("label:Projects");
  results.there = await measure("there", async () => {
    await app.press("role:tab >> nth=1");
    await app.waitUntil(got("switched"), { timeout: 120 * second });
  });
  await pause(2 * second);
  await app.keyboard.press("mod+shift+7");
  results.back = await measure("back", async () => {
    await app.press("role:tab >> nth=0");
    await app.waitUntil(got("switched"), { timeout: 120 * second });
  });
  await app.keyboard.press("mod+shift+8");
  await pause(50);
  console.log(`PROFILE_BACK ${app.storage().profile ?? "{}"}`);
  // Many small batches arriving during a machine switch (40 rows per batch).
  await app.keyboard.press("mod+shift+6");
  await pause(2 * second);
  results.thereSmall = await measure("there_small", async () => {
    await app.press("role:tab >> nth=1");
    await app.waitUntil(got("switched"), { timeout: 120 * second });
  });
  await pause(2 * second);
  results.backSmall = await measure("back_small", async () => {
    await app.press("role:tab >> nth=0");
    await app.waitUntil(got("switched"), { timeout: 120 * second });
  });
  for (const clock of [results.there!, results.back!, results.thereSmall!, results.backSmall!]) {
    expect(clock.offline).toEqual({ nodes: 0, error: "" });
    expect(clock.connected).toBe(1);
    expect(clock.switch!).toBeLessThanOrEqual(100);
    expect(clock.switchBusyMs ?? 0).toBeLessThanOrEqual(200);
  }
  for (const name of ["home", "conversation", "project"])
    expect(results[name]!.busy - results.quiet!.busy).toBeLessThan(25);
  for (const clock of Object.values(results).slice(1)) expect(clock.longest).toBeLessThan(100);
}, 900000);
