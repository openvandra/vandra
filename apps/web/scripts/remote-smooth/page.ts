// The page side of the remote-smoothness comparison, run in headless
// Chrome by run.ts: a page's video and input go through a simulated slow,
// lossy link, once as the client handled them before (old) and once as
// it does now (new). Everything is synthetic and seeded.
// @ts-nocheck: bundled by run.ts, which maps the two video modules.
import { RemoteVideo as NewVideo } from "bench:new-video";
import { RemoteVideo as OldVideo } from "bench:old-video";
import { InputPacer } from "../../src/sessions/remoteInputPacer.ts";

type Link = { bytesPerMs: number; delayMs: number; loss: number; rtoMs: [number, number] };

// rng is a seeded generator, so a scenario's link is the same each run.
function rng(seed: number) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

// wire is one direction of a reliable, ordered connection: it sends at
// its rate, after its delay; a lost record holds back everything after it
// until it is sent again, as over TCP.
function wire(link: Link, seed: number) {
  const random = rng(seed);
  let free = 0;
  let last = 0;
  return (at: number, bytes: number) => {
    free = Math.max(free, at) + bytes / link.bytesPerMs;
    let arrive = free + link.delayMs;
    if (random() < link.loss) arrive += link.rtoMs[0] + random() * (link.rtoMs[1] - link.rtoMs[0]);
    last = Math.max(last, arrive);
    return { sent: free, arrive: last };
  };
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const quantile = (xs: number[], q: number) => {
  if (!xs.length) return 0;
  const s = [...xs].sort((a, b) => a - b);
  return Math.round(s[Math.min(s.length - 1, Math.floor(q * s.length))] * 10) / 10;
};
const summary = (xs: number[]) => ({
  n: xs.length,
  p50: quantile(xs, 0.5),
  p95: quantile(xs, 0.95),
  max: quantile(xs, 1),
});

// Draws on any canvas are counted against the display frame they fall in:
// one drawn in a frame's callbacks shows in it, one drawn between frames
// in the next. frameStart is when each frame began.
let frameNo = 0;
let inFrame = false;
const frameStart: number[] = [];
const after = new MessageChannel();
after.port1.onmessage = () => {
  inFrame = false;
};
type Draw = { frame: number; at: number; ts: number; shownIn: number };
let recording: { draws: Draw[]; drawMs: number } | undefined;
const drawImage = CanvasRenderingContext2D.prototype.drawImage;
CanvasRenderingContext2D.prototype.drawImage = function (this: unknown, ...args: unknown[]) {
  const start = performance.now();
  drawImage.apply(this, args as never);
  if (recording) {
    const f = args[0] as { timestamp?: number };
    recording.drawMs += performance.now() - start;
    recording.draws.push({
      frame: frameNo,
      at: start,
      ts: (f.timestamp ?? 0) / 1000,
      shownIn: inFrame ? frameNo : frameNo + 1,
    });
  }
};
const tick = (now: number) => {
  frameNo++;
  frameStart[frameNo] = now;
  inFrame = true;
  after.port2.postMessage(0);
  requestAnimationFrame(tick);
};
requestAnimationFrame(tick);

type VideoScenario = {
  name: string;
  link: Link;
  seconds: number;
  // loseKeyAt drops the key piece of a size change at that second, as a
  // view stuck with pieces it cannot decode.
  loseKeyAt?: number;
};

async function encoderConfig(width: number, height: number) {
  for (const codec of ["vp09.00.10.08", "vp8"]) {
    const config = {
      codec,
      width,
      height,
      bitrate: 1_500_000,
      framerate: 60,
      latencyMode: "realtime" as const,
    };
    if ((await VideoEncoder.isConfigSupported(config)).supported) return config;
  }
  throw new Error("no video encoder");
}

async function runVideo(impl: "old" | "new", s: VideoScenario, seed: number) {
  const send = wire(s.link, seed);
  const Video = impl === "old" ? OldVideo : NewVideo;
  const rec = { draws: [] as Draw[], drawMs: 0 };
  let wantKey = true;
  let keyRequests = 0;
  let reopened = 0;
  let pieces = 0;
  let dropKey = false;
  let video: InstanceType<typeof NewVideo>;
  const stats: Record<string, number>[] = [];
  const open = () => {
    const v = new Video(
      () => {},
      () => {
        // As RemotePage does: the view opens again after a second, from a key piece.
        reopened++;
        stats.push({ ...(v.stats ?? {}) });
        v.canvas.remove();
        setTimeout(() => {
          if (!running) return;
          wantKey = true;
          open();
        }, 1000);
      },
      () => {
        keyRequests++;
        wantKey = true;
      },
    );
    document.body.append(v.canvas);
    video = v;
  };
  open();
  let width = 640;
  let height = 360;
  let config = await encoderConfig(width, height);
  const encoder = new VideoEncoder({
    output: (chunk) => {
      const data = new Uint8Array(chunk.byteLength);
      chunk.copyTo(data);
      const key = chunk.type === "key";
      if (key && dropKey) {
        dropKey = false;
        return;
      }
      const piece = {
        codec: config.codec,
        key,
        codedWidth: width,
        codedHeight: height,
        width,
        height,
        timestamp: BigInt(chunk.timestamp),
        data,
      };
      const now = performance.now();
      const { arrive } = send(now, data.length + 64);
      setTimeout(
        () => {
          if (!running) return;
          pieces++;
          video.piece(piece);
        },
        Math.max(0, arrive - now),
      );
    },
    error: (e) => {
      throw e;
    },
  });
  encoder.configure(config);
  const canvas = new OffscreenCanvas(width, height);
  const ctx = canvas.getContext("2d")!;
  let running = true;
  recording = rec;
  const start = performance.now();
  for (let i = 0; performance.now() - start < s.seconds * 1000; i++) {
    const now = performance.now();
    if (s.loseKeyAt !== undefined && !dropKey && i === Math.round(s.loseKeyAt * 60)) {
      width = 800;
      height = 450;
      canvas.width = width;
      canvas.height = height;
      config = await encoderConfig(width, height);
      encoder.configure(config);
      wantKey = true;
      dropKey = true;
    }
    ctx.fillStyle = `hsl(${(i * 3) % 360} 60% 50%)`;
    ctx.fillRect(0, 0, width, height);
    ctx.fillStyle = "#fff";
    ctx.fillRect((i * 7) % width, (i * 3) % height, 80, 80);
    ctx.font = "48px sans-serif";
    ctx.fillText(String(i), 20, 60);
    const frame = new VideoFrame(canvas, { timestamp: Math.round(now * 1000) });
    if (encoder.encodeQueueSize < 2) {
      encoder.encode(frame, { keyFrame: wantKey });
      wantKey = false;
    }
    frame.close();
    const next = start + ((i + 1) * 1000) / 60;
    await sleep(Math.max(0, next - performance.now()));
  }
  await sleep(1500);
  running = false;
  recording = undefined;
  encoder.close();
  stats.push({ ...(video.stats ?? {}) });
  video.close();
  video.canvas.remove();
  const draws = rec.draws;
  const frames = new Set(draws.map((d) => d.frame)).size;
  const gaps: number[] = [];
  for (let i = 1; i < draws.length; i++) gaps.push(draws[i].at - draws[i - 1].at);
  if (draws.length) gaps.push(start + s.seconds * 1000 - draws[draws.length - 1].at);
  const stalls = gaps.filter((g) => g > 100);
  const sum = (k: string) => stats.reduce((a, x) => a + (x[k] ?? 0), 0);
  return {
    impl,
    scenario: s.name,
    pieces,
    draws: draws.length,
    // drawFrames are display frames with a draw; extraDraws, draws beyond
    // one a display frame, which no one sees.
    drawFrames: frames,
    extraDraws: draws.length - frames,
    drawMainThreadMs: Math.round(rec.drawMs),
    latencyMs: summary(draws.map((d) => d.at - d.ts)),
    // shownLatencyMs is until the frame it shows in began.
    shownLatencyMs: summary(
      draws.filter((d) => frameStart[d.shownIn]).map((d) => frameStart[d.shownIn] - d.ts),
    ),
    stutters: stalls.length,
    frozenMs: Math.round(stalls.reduce((a, b) => a + b, 0)),
    longestFreezeMs: Math.round(Math.max(0, ...gaps)),
    keyRequests,
    reopened,
    superseded: sum("superseded"),
    backlogs: sum("backlogs"),
    stalls: sum("stalls"),
    watchdogReopens: sum("reopened"),
  };
}

type InputScenario = {
  name: string;
  link: Link;
  // drains says a send is taken only once the link has sent it, as when
  // its window is full; else at once, as keywire takes a channel message.
  drains: boolean;
};

// Each message is a BrowserInput with the channel's framing.
const messageBytes = 64;

type Event = { at: number; kind: string; seq: number; deltaY?: number };
type Input = { kind: { case: string; value: Record<string, unknown> } };
let input:
  | { impl: string; s: InputScenario; events: Event[]; arrivals: Event[]; stop: () => void }
  | undefined;

// inputStart takes the page's own pointer and wheel events, as run.ts
// dispatches them through Chrome, and sends them over the link: each at
// once (old) or paced (new).
function inputStart(impl: "old" | "new", s: InputScenario, seed: number) {
  const link = wire(s.link, seed);
  const events: Event[] = [];
  const arrivals: Event[] = [];
  const send = (i: Input) => {
    const now = performance.now();
    const { sent, arrive } = link(now, messageBytes);
    const v = i.kind.value;
    arrivals.push({
      at: arrive,
      kind: i.kind.case === "pointer" ? String(v.type) : i.kind.case,
      seq: Number(v.seq),
      ...(i.kind.case === "wheel" ? { deltaY: Number(v.deltaY) } : {}),
    });
    return s.drains ? sleep(sent - now) : Promise.resolve();
  };
  const pacer = impl === "new" ? new InputPacer(send) : undefined;
  const push = (i: Input) => (pacer ? pacer.push(i) : void send(i));
  let seq = 0;
  const pointer = (type: string) => (e: PointerEvent) => {
    // Its time is when the mouse moved, before Chrome held it for a frame.
    events.push({ at: e.timeStamp, kind: type, seq: ++seq });
    const button = type === "move" ? "" : "left";
    push({
      kind: {
        case: "pointer",
        value: { type, x: e.clientX, y: e.clientY, button, buttons: e.buttons, seq },
      },
    });
  };
  const wheel = (e: WheelEvent) => {
    e.preventDefault();
    events.push({ at: e.timeStamp, kind: "wheel", seq: ++seq, deltaY: e.deltaY });
    push({
      kind: {
        case: "wheel",
        value: { x: e.clientX, y: e.clientY, deltaX: e.deltaX, deltaY: e.deltaY, seq },
      },
    });
  };
  const move = pointer("move");
  const down = pointer("down");
  const up = pointer("up");
  addEventListener("pointermove", move);
  addEventListener("pointerdown", down);
  addEventListener("pointerup", up);
  addEventListener("wheel", wheel, { passive: false });
  input = {
    impl,
    s,
    events,
    arrivals,
    stop: () => {
      removeEventListener("pointermove", move);
      removeEventListener("pointerdown", down);
      removeEventListener("pointerup", up);
      removeEventListener("wheel", wheel);
      pacer?.close();
    },
  };
}

// inputFinish says what became of the input since inputStart.
async function inputFinish(dispatched: number) {
  await sleep(300);
  if (!input) throw new Error("no input started");
  const { impl, s, events, arrivals, stop } = input;
  input = undefined;
  stop();
  const end = Math.max(...events.map((e) => e.at));
  // A move's latency is until the Node has it, or a newer position.
  const moveLatency: number[] = [];
  const clickLatency: number[] = [];
  const moves = events.filter((e) => e.kind === "move");
  const moveArrivals = arrivals.filter((a) => a.kind === "move");
  let j = 0;
  for (const e of moves) {
    while (j < moveArrivals.length && moveArrivals[j].seq < e.seq) j++;
    if (j < moveArrivals.length) moveLatency.push(moveArrivals[j].at - e.at);
  }
  const bySeq = new Map(arrivals.map((a) => [a.seq, a]));
  for (const e of events)
    if (e.kind === "down" || e.kind === "up") {
      const a = bySeq.get(e.seq);
      if (a) clickLatency.push(a.at - e.at);
    }
  const buttons = (xs: Event[]) =>
    xs
      .filter((x) => x.kind === "down" || x.kind === "up")
      .map((x) => x.kind)
      .join();
  const scroll = (xs: Event[]) => xs.reduce((a, x) => a + (x.deltaY ?? 0), 0);
  return {
    impl,
    scenario: s.name,
    dispatched,
    events: events.length,
    sent: arrivals.length,
    bytes: arrivals.length * messageBytes,
    moveLatencyMs: summary(moveLatency),
    clickLatencyMs: summary(clickLatency),
    // Nothing a person must not lose is lost: every press and release, in
    // order, all the scrolling, and the last position.
    pressesKept: buttons(arrivals) === buttons(events),
    scrollKept: scroll(arrivals) === scroll(events),
    lastMoveKept: moveArrivals.at(-1)?.seq === moves.at(-1)?.seq,
    drainedAfterMs: Math.round(Math.max(0, ...arrivals.map((a) => a.at)) - end),
  };
}

// runVideoBench runs every video scenario with both handlings, old first
// then new, on the same seeded link.
async function runVideoBench(cfg: { seed: number; video: VideoScenario[] }) {
  const video = [];
  for (const s of cfg.video)
    for (const impl of ["old", "new"] as const) video.push(await runVideo(impl, s, cfg.seed));
  return { userAgent: navigator.userAgent, video };
}

Object.assign(globalThis, { runVideoBench, inputStart, inputFinish });
