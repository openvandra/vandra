import { expect, open, test } from "nsh/test";

type Clock = {
  at: number;
  busy: number;
  longest: number;
  late: number[];
  maxFrameGapMs: number;
  lateFrames: number[];
  connected: number;
  offline: { nodes: number; error: string };
  switch?: number;
  open?: number;
};

const second = 1000;
const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

// Regression check for scroll blanking on 3,700-session networks: while agents
// actively tick sessions and usage (and again after settling idle), rapid
// sidebar and conversation scrolling must keep both event-loop stalls and rAF
// frame gaps within 100 ms so virtual_list cells stay painted.
test("scrolling stays within 100 ms frame gaps on a 3,700-session network", async () => {
  const app = await open("../LargeNodesProbe.tsx", {
    platform: "macos",
    width: 960,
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
    console.log(`SCROLL_BLANK ${name} ${JSON.stringify(clock)}`);
    return clock;
  };
  const measure = async (name: string, step: () => Promise<unknown>) => {
    await app.keyboard.press("mod+shift+1");
    await pause(50);
    await step();
    return read(name);
  };
  const scrollSidebar = async () => {
    for (const dy of [1400, 1400, 1400, -1400, -1400, -1400]) {
      await app.scroll("id:agent-app-sidebar-navigation", dy);
      await pause(300);
    }
  };
  const got = (name: string) => () => !!app.storage()[name];

  await app.waitUntil(got("started"), { timeout: 120 * second });
  await pause(2 * second);

  await app.keyboard.press("mod+shift+3");
  const activeScroll = await measure("active_scroll", async () => {
    await scrollSidebar();
  });

  await app.keyboard.press("mod+shift+4");
  await pause(5 * second);
  const idleScroll = await measure("idle_scroll", async () => {
    await scrollSidebar();
  });

  await app.scroll("id:agent-app-sidebar-navigation", -6000);
  await pause(200);
  await app.keyboard.press("mod+shift+3");
  const convScroll = await measure("conv_scroll", async () => {
    await app.press("text:Synthetic conversation 0: a longer title, as p >> nth=0");
    await app.waitUntil(got("opened"), { timeout: 60 * second });
    for (const dy of [-1200, -1200, 1200, 1200]) {
      await app.scroll("id:transcript", dy);
      await pause(300);
    }
  });

  for (const clock of [activeScroll, idleScroll, convScroll]) {
    expect(clock.longest).toBeLessThanOrEqual(100);
    expect(clock.maxFrameGapMs).toBeLessThanOrEqual(100);
  }
}, 600_000);
