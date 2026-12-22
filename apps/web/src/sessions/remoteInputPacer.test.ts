import { create } from "@bufbuild/protobuf";
import { type BrowserInput, BrowserInputSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { InputPacer, type PacerClock } from "./remoteInputPacer.ts";

const move = (x: number, buttons = 0) =>
  create(BrowserInputSchema, {
    kind: { case: "pointer", value: { type: "move", x, y: 0, buttons } },
  });
const press = (type: "down" | "up", x: number) => {
  const buttons = type === "down" ? 1 : 0;
  return create(BrowserInputSchema, {
    kind: { case: "pointer", value: { type, x, y: 0, button: "left", buttons } },
  });
};
const wheel = (deltaY: number, x = 0) =>
  create(BrowserInputSchema, { kind: { case: "wheel", value: { x, y: 0, deltaY } } });
const key = (k: string) =>
  create(BrowserInputSchema, { kind: { case: "key", value: { type: "down", key: k } } });

function describeInput(i: BrowserInput): string {
  const k = i.kind;
  if (k.case === "pointer") return `${k.value.type}@${k.value.x}`;
  if (k.case === "wheel") return `wheel${k.value.deltaY}@${k.value.x}`;
  if (k.case === "key") return `key ${k.value.key}`;
  return String(k.case);
}

// harness is a pacer over a channel whose sends are taken when it says.
function harness() {
  const frames: (() => void)[] = [];
  let at = 0;
  const clock: PacerClock = {
    now: () => at,
    frame: (go) => {
      frames.push(go);
      return () => {
        const i = frames.indexOf(go);
        if (i >= 0) frames.splice(i, 1);
      };
    },
  };
  const sent: string[] = [];
  const untaken: (() => void)[] = [];
  let taking = true;
  const pacer = new InputPacer((input) => {
    sent.push(describeInput(input));
    if (taking) return Promise.resolve();
    return new Promise<void>((r) => untaken.push(r));
  }, clock);
  return {
    pacer,
    sent,
    // tick runs the next display frame, after what was taken before it.
    tick: async () => {
      await Promise.resolve();
      at += 16;
      for (const go of frames.splice(0)) go();
      await Promise.resolve();
    },
    block: () => {
      taking = false;
    },
    take: async () => {
      taking = true;
      for (const r of untaken.splice(0)) r();
      await Promise.resolve();
      await Promise.resolve();
    },
  };
}

describe("InputPacer", () => {
  it("sends the first move at once and then the newest a display frame", async () => {
    const h = harness();
    for (let x = 1; x <= 8; x++) h.pacer.push(move(x));
    expect(h.sent).toEqual(["move@1"]);
    await h.tick();
    expect(h.sent).toEqual(["move@1", "move@8"]);
    expect(h.pacer.stats).toMatchObject({ events: 8, sent: 2, merged: 6 });
  });

  it("sends presses and keys at once, after the moves before them, unfolded", async () => {
    const h = harness();
    h.pacer.push(move(1));
    h.pacer.push(move(2));
    h.pacer.push(press("down", 2));
    // A drag's moves are not folded into the moves before the press.
    h.pacer.push(move(3, 1));
    h.pacer.push(move(4, 1));
    h.pacer.push(press("up", 4));
    h.pacer.push(press("down", 4));
    h.pacer.push(press("up", 4));
    h.pacer.push(key("a"));
    expect(h.sent).toEqual([
      "move@1",
      "move@2",
      "down@2",
      "move@4",
      "up@4",
      "down@4",
      "up@4",
      "key a",
    ]);
    await h.tick();
    expect(h.sent).toHaveLength(8);
  });

  it("sums scrolling at one point and keeps another point's apart", async () => {
    const h = harness();
    for (let i = 0; i < 5; i++) h.pacer.push(wheel(10));
    h.pacer.push(wheel(7, 50));
    expect(h.sent).toEqual(["wheel10@0", "wheel40@0"]);
    // The other point's waits for the first to be taken, then goes.
    await h.tick();
    await h.tick();
    expect(h.sent).toEqual(["wheel10@0", "wheel40@0", "wheel7@50"]);
  });

  it("holds the newest move while earlier sends are not taken, then sends it", async () => {
    const h = harness();
    h.block();
    h.pacer.push(key("a"));
    for (let x = 1; x <= 50; x++) {
      h.pacer.push(move(x));
      await h.tick();
    }
    expect(h.sent).toEqual(["key a"]);
    expect(h.pacer.stats.held).toBeGreaterThan(0);
    // A key still goes at once, after the held move.
    h.pacer.push(key("b"));
    expect(h.sent).toEqual(["key a", "move@50", "key b"]);
    h.pacer.push(move(51));
    await h.tick();
    await h.take();
    await h.tick();
    expect(h.sent).toEqual(["key a", "move@50", "key b", "move@51"]);
  });
});
