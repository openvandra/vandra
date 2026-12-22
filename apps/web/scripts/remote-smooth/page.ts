// @ts-nocheck: bundled by run.ts, which maps the two video modules.
// The page side of the remote-smoothness comparison, run in headless
// Chrome by run.ts: a page's video and input go through a simulated slow,
// lossy link, once as the client handled them before (old) and once as
// it does now (new). Everything is synthetic and seeded.
import { RemoteVideo as NewVideo } from "bench:new-video";
import { RemoteVideo as OldVideo } from "bench:old-video";
import { createElement } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRemotePage } from "../../src/components/browser-remote.tsx";
import { browserInput } from "../../src/sessions/remoteInput.ts";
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

// packet is how much of a write goes in one packet: each has its own
// fate, so a large piece is likelier to lose one than a small one.
const packet = 1200;

// wire is one direction of a reliable, ordered connection: it sends at
// its rate, after its delay; a lost packet comes a timeout after it was
// first sent and holds back everything after it, as over TCP. stats
// count the packets and those lost, to show the loss reached the link.
function wire(link: Link, seed: number) {
  const random = rng(seed);
  let free = 0;
  let last = 0;
  const stats = { packets: 0, lost: 0 };
  const send = (at: number, bytes: number) => {
    const begin = Math.max(free, at);
    free = begin + bytes / link.bytesPerMs;
    let arrive = free + link.delayMs;
    const n = Math.max(1, Math.ceil(bytes / packet));
    for (let i = 0; i < n; i++) {
      stats.packets++;
      if (random() >= link.loss) continue;
      stats.lost++;
      const out = begin + Math.min(bytes, (i + 1) * packet) / link.bytesPerMs;
      const rto = link.rtoMs[0] + random() * (link.rtoMs[1] - link.rtoMs[0]);
      arrive = Math.max(arrive, out + link.delayMs + rto);
    }
    last = Math.max(last, arrive);
    return { sent: free, arrive: last };
  };
  return Object.assign(send, { stats });
}

// fifo hands items over in the order given, each once its time comes, as
// a connection does: one timer for the head, never one an item, whose
// rounding could let a later item overtake an earlier one.
function fifo<T>(deliver: (item: T) => void) {
  const queue: { at: number; item: T }[] = [];
  let timer: ReturnType<typeof setTimeout> | undefined;
  const pump = () => {
    timer = undefined;
    const now = performance.now();
    while (queue.length && queue[0].at <= now) deliver(queue.shift().item);
    if (queue.length) timer = setTimeout(pump, Math.max(0, queue[0].at - now));
  };
  return {
    push(at: number, item: T) {
      queue.push({ at, item });
      timer ??= setTimeout(pump, Math.max(0, at - performance.now()));
    },
    clear() {
      queue.length = 0;
      if (timer !== undefined) clearTimeout(timer);
      timer = undefined;
    },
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
  const f = args[0] as { timestamp?: number };
  // Only video pictures count: the panel's own canvas draws are not.
  if (recording && typeof f.timestamp === "number") {
    recording.drawMs += performance.now() - start;
    recording.draws.push({
      frame: frameNo,
      at: start,
      ts: f.timestamp / 1000,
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

// runVideo streams a synthetic page for s.seconds. delivery is "fifo", as
// a connection delivers, or "timers", a timer a piece as this comparison
// first did, to see what that did.
async function runVideo(
  impl: "old" | "new",
  s: VideoScenario,
  seed: number,
  delivery: "fifo" | "timers",
) {
  const send = wire(s.link, seed);
  const Video = impl === "old" ? OldVideo : NewVideo;
  const rec = { draws: [] as Draw[], drawMs: 0 };
  let wantKey = true;
  let keyRequests = 0;
  let reopened = 0;
  let pieces = 0;
  let outOfOrder = 0;
  let dropKey = false;
  let running = true;
  // encoded are pieces put on the link; encodeError, why encoding stopped.
  let encoded = 0;
  let encodeError = "";
  let video: InstanceType<typeof NewVideo>;
  // view counts the views: pieces sent to one are not given to the next,
  // as the Node starts a new stream for each.
  let view = 0;
  let lastTimestamp = -1;
  const stats: Record<string, number | string>[] = [];
  const give = (p: { view: number; piece: unknown; timestamp: number }) => {
    if (!running || p.view !== view) return;
    pieces++;
    if (p.timestamp < lastTimestamp) outOfOrder++;
    lastTimestamp = p.timestamp;
    video.piece(p.piece);
  };
  const queue = fifo(give);
  const open = () => {
    view++;
    lastTimestamp = -1;
    const v = new Video(
      () => {},
      () => {
        // As RemotePage does: the view opens again after a second, from a key piece.
        reopened++;
        stats.push({ ...(v.stats ?? {}) });
        v.canvas.remove();
        view++;
        queue.clear();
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
      encoded++;
      const now = performance.now();
      const { arrive } = send(now, data.length + 64);
      const item = { view, piece, timestamp: chunk.timestamp };
      if (delivery === "fifo") queue.push(arrive, item);
      else setTimeout(() => give(item), Math.max(0, arrive - now));
    },
    error: (e) => {
      encodeError = String(e);
    },
  });
  encoder.configure(config);
  const canvas = new OffscreenCanvas(width, height);
  const ctx = canvas.getContext("2d");
  recording = rec;
  const start = performance.now();
  const firstFrame = frameNo + 1;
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
  const lastFrame = frameNo;
  await sleep(1500);
  running = false;
  recording = undefined;
  queue.clear();
  encoder.close();
  stats.push({ ...(video.stats ?? {}) });
  video.close();
  video.canvas.remove();
  if (encodeError) throw new Error(`${impl} ${s.name}: encoding failed: ${encodeError}`);
  const draws = rec.draws;
  const frames = new Set(draws.map((d) => d.frame)).size;
  // From the start, so the wait for the first picture counts, to the end.
  const end = start + s.seconds * 1000;
  const times = [start, ...draws.map((d) => d.at).filter((t) => t < end), end];
  const gaps: number[] = [];
  for (let i = 1; i < times.length; i++) gaps.push(times[i] - times[i - 1]);
  const stalls = gaps.filter((g) => g > 100);
  // age is, at each display frame of the run, how old the picture it
  // shows is: since the start while none is shown yet. It counts what
  // was never shown, and the wait for the first picture and after the
  // last, which latencies of pictures drawn do not.
  const age: number[] = [];
  let shown = -1;
  for (let f = firstFrame; f <= lastFrame; f++) {
    while (shown + 1 < draws.length && draws[shown + 1].shownIn <= f) shown++;
    const at = frameStart[f];
    if (at === undefined) continue;
    age.push(at - (shown >= 0 ? draws[shown].ts : start));
  }
  // Of the draws a display frame shows, only its last is seen.
  const seen = new Map<number, number>();
  for (const d of draws) if (d.shownIn <= lastFrame) seen.set(d.shownIn, d.ts);
  const shownPictures = new Set(seen.values()).size;
  const sum = (k: string) => stats.reduce((a, x) => a + (Number(x[k]) || 0), 0);
  return {
    impl,
    scenario: s.name,
    delivery,
    encoded,
    pieces,
    // unshown were put on the link but never shown: dropped, superseded
    // or late.
    unshown: encoded - shownPictures,
    packets: send.stats.packets,
    lostPackets: send.stats.lost,
    outOfOrder,
    draws: draws.length,
    // drawFrames are display frames with a draw; extraDraws, draws beyond
    // one a display frame, which no one sees.
    drawFrames: frames,
    extraDraws: draws.length - frames,
    drawMainThreadMs: Math.round(rec.drawMs),
    firstPictureMs: draws.length ? Math.round(draws[0].at - start) : -1,
    latencyMs: summary(draws.map((d) => d.at - d.ts)),
    // shownLatencyMs is until the frame it shows in began.
    shownLatencyMs: summary(
      draws.filter((d) => frameStart[d.shownIn]).map((d) => frameStart[d.shownIn] - d.ts),
    ),
    ageMs: {
      ...summary(age),
      mean: Math.round(age.reduce((a, b) => a + b, 0) / (age.length || 1)),
    },
    stutters: stalls.length,
    frozenMs: Math.round(stalls.reduce((a, b) => a + b, 0)),
    longestFreezeMs: Math.round(Math.max(...gaps)),
    keyRequests,
    reopened,
    superseded: sum("superseded"),
    backlogs: sum("backlogs"),
    stalls: sum("stalls"),
    watchdogReopens: sum("reopened"),
    decoderErrors: sum("errors"),
    lastError:
      stats
        .map((x) => x.lastError)
        .filter(Boolean)
        .at(-1) ?? "",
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
let input:
  | {
      impl: string;
      s: InputScenario;
      events: Event[];
      arrivals: Event[];
      link: ReturnType<typeof wire>;
      stop: () => void;
    }
  | undefined;

// The page as the panel shows it: agentui's remote page on a canvas, its
// input as the panel takes it.
const host = document.createElement("div");
host.style.cssText = "position:fixed;left:0;top:0;width:1000px";
document.body.append(host);
const surface = document.createElement("canvas");
surface.width = 800;
surface.height = 600;
const root = createRoot(host);
let onInput: (i: unknown) => void = () => {};
root.render(
  createElement(BrowserRemotePage, {
    title: "bench",
    host: "bench.invalid",
    remote: { frame: { canvas: surface, width: 800, height: 600 } },
    onInput: (i: unknown) => onInput(i),
  }),
);

// inputStart takes the mouse as run.ts dispatches it through Chrome, to
// agentui's remote page, which sends moves once a frame; what it sends
// goes over the link at once (old) or paced (new).
function inputStart(impl: "old" | "new", s: InputScenario, seed: number) {
  const link = wire(s.link, seed);
  const events: Event[] = [];
  const arrivals: Event[] = [];
  // seqOf is the newest event each input stands for.
  const seqOf = new WeakMap<object, number>();
  const send = (i: { kind: { case: string; value: Record<string, unknown> } }) => {
    const now = performance.now();
    const { sent, arrive } = link(now, messageBytes);
    const v = i.kind.value;
    arrivals.push({
      at: arrive,
      kind: i.kind.case === "pointer" ? String(v.type) : i.kind.case,
      seq: seqOf.get(v) ?? -1,
      ...(i.kind.case === "wheel" ? { deltaY: Number(v.deltaY) } : {}),
    });
    return s.drains ? sleep(sent - now) : Promise.resolve();
  };
  const pacer = impl === "new" ? new InputPacer(send) : undefined;
  let seq = 0;
  let lastMove = 0;
  // The window sees each event before the page does.
  const seen = (kind: string) => (e: PointerEvent | WheelEvent) => {
    seq++;
    if (kind === "move") lastMove = seq;
    events.push({
      at: e.timeStamp,
      kind,
      seq,
      ...(kind === "wheel" ? { deltaY: (e as WheelEvent).deltaY } : {}),
    });
  };
  const listeners: [string, (e: never) => void][] = [
    ["pointermove", seen("move")],
    ["pointerdown", seen("down")],
    ["pointerup", seen("up")],
    ["wheel", seen("wheel")],
  ];
  for (const [type, l] of listeners) addEventListener(type, l, { capture: true });
  onInput = (remote: { type: string; action?: string }) => {
    const m = browserInput(remote);
    if (!m) return;
    // A move goes a frame after its event, as the newest move.
    const moving = remote.type === "pointer" && remote.action === "move";
    seqOf.set(m.kind.value, moving ? lastMove : seq);
    if (pacer) pacer.push(m);
    else void send(m);
  };
  input = {
    impl,
    s,
    events,
    arrivals,
    link,
    stop: () => {
      for (const [type, l] of listeners) removeEventListener(type, l, { capture: true });
      onInput = () => {};
      pacer?.close();
    },
  };
}

// inputFinish says what became of the input since inputStart.
async function inputFinish(dispatched: number) {
  await sleep(300);
  if (!input) throw new Error("no input started");
  const { impl, s, events, arrivals, link, stop } = input;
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
    packets: link.stats.packets,
    lostPackets: link.stats.lost,
    moveLatencyMs: summary(moveLatency),
    clickLatencyMs: summary(clickLatency),
    // Nothing a person must not lose is lost: every press and release, in
    // order, all the scrolling, and the last position.
    pressesKept: events.some((e) => e.kind === "down") && buttons(arrivals) === buttons(events),
    scrollKept: scroll(arrivals) === scroll(events),
    lastMoveKept: moves.length > 0 && moveArrivals.at(-1)?.seq === moves.at(-1)?.seq,
    drainedAfterMs: Math.round(Math.max(0, ...arrivals.map((a) => a.at)) - end),
  };
}

// runVideoBench runs every video scenario with both handlings, old first
// then new, on the same seeded link, delivered as delivery says.
async function runVideoBench(cfg: {
  seed: number;
  video: VideoScenario[];
  delivery: "fifo" | "timers";
}) {
  const video = [];
  for (const s of cfg.video)
    for (const impl of ["old", "new"] as const)
      video.push(await runVideo(impl, s, cfg.seed, cfg.delivery));
  return { userAgent: navigator.userAgent, video };
}

Object.assign(globalThis, { runVideoBench, inputStart, inputFinish });
