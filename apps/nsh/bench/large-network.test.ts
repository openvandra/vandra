import { expect, open, test } from "nsh/test";

// A synthetic Network at the scale where clicks used to stall the app for
// seconds: each step is timed from the press until the app is quiet again,
// including the test driver's settling. `--trace` shows each step's commit.
test("a large Network answers clicks and live updates promptly", async () => {
  const at = performance.now();
  const app = await open("../LargeNetworkProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const timings: Record<string, number> = { open: performance.now() - at };
  const step = async (name: string, selector: string) => {
    const start = performance.now();
    await app.press(selector);
    timings[name] = performance.now() - start;
  };
  await step("quiet", "id:probe-quiet");
  await step("live", "id:probe-live");
  await step("turn", "id:probe-turn");
  await step("conversation", "id:sidebar-row:node-0-s22 >> role:button >> nth=0");
  await step("conversation2", "id:sidebar-row:node-0-s23 >> role:button >> nth=0");
  await step("liveInConversation", "id:probe-live");
  await step("project", "id:sidebar-row:/work/sam/code/app-01 >> role:button >> nth=0");
  await step("home", "label:Projects");
  await step("liveAtHome", "id:probe-live");
  console.log(`LARGE_NETWORK ${JSON.stringify(timings)}`);
  // A snapshot that changes nothing shown, and a live tick, leave the sidebar
  // and the home page's rows in place; before, each rebuilt the sidebar.
  for (const name of ["quiet", "live", "liveInConversation", "liveAtHome"])
    expect(timings[name]!).toBeLessThan(500);
  for (const name of ["turn", "conversation", "conversation2", "project", "home"])
    expect(timings[name]!).toBeLessThan(1000);
}, 300000);
