// run.ts compares how a remote page's video and input fare over a slow,
// lossy link, as the client handled them before and as it does now, in
// headless Chrome:
//
//   node scripts/remote-smooth/run.ts --old <remoteVideo.ts before> [--seeds 7,8,9] [--out dir]
//
// The old video module is the one the change replaced; the old input is
// each event sent at once, as before. CHROME names the browser, else the
// usual places are tried. It fails if the new handling loses a press, a
// release, scrolling or the last position, draws twice a display frame,
// its decoder fails on pieces in order, or it stays stuck; and if any
// video draws nothing, any input has no latency to measure, or a lossy
// link lost no packet: a run that measured nothing is not a result.
// Input goes through agentui's remote page, as in the panel. Video goes
// in order, as over a connection; it also goes once with a timer a piece,
// as this comparison first did, to show what that did. Everything it
// sends is synthetic.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { build } from "vite";

const here = dirname(fileURLToPath(import.meta.url));
const args = process.argv.slice(2);
const arg = (name: string) => {
  const i = args.indexOf(`--${name}`);
  return i >= 0 ? args[i + 1] : undefined;
};
const old = arg("old");
if (!old || !existsSync(old)) throw new Error("--old <remoteVideo.ts before the change> is needed");
const out = resolve(arg("out") ?? "remote-smooth-results");
// seeds are the links each scenario runs on: one run says little.
const seeds = (arg("seeds") ?? "7,8,9").split(",").map(Number);

const link = (bytesPerMs: number, delayMs: number, loss = 0, rtoMs = [200, 400]) => ({
  bytesPerMs,
  delayMs,
  loss,
  rtoMs,
});
const video = [
  { name: "steady (40 Mbit/s, 20 ms)", link: link(5000, 20), seconds: 6 },
  {
    name: "slow, lossy (3.2 Mbit/s, 80 ms, 3% loss)",
    link: link(400, 80, 0.03),
    seconds: 8,
  },
  { name: "stuck (key piece lost at 2 s)", link: link(5000, 20), seconds: 12, loseKeyAt: 2 },
];
const input = [
  { name: "fast (8 Mbit/s, 10 ms)", link: link(1000, 10), drains: false },
  { name: "slow, lossy (64 kbit/s, 80 ms, 3% loss)", link: link(8, 80, 0.03), drains: false },
  {
    name: "congested (24 kbit/s, 80 ms, 3% loss)",
    link: link(3, 80, 0.03),
    drains: false,
  },
  {
    name: "congested, send waits for the link",
    link: link(3, 80, 0.03),
    drains: true,
  },
];

async function bundle(): Promise<string> {
  const built = await build({
    configFile: false,
    root: here,
    logLevel: "warn",
    plugins: [react()],
    define: { "process.env.NODE_ENV": JSON.stringify("production") },
    resolve: {
      alias: {
        "@": resolve(here, "../../src"),
        "bench:new-video": resolve(here, "../../src/sessions/remoteVideo.ts"),
        "bench:old-video": resolve(old as string),
      },
    },
    build: {
      write: false,
      minify: false,
      lib: { entry: resolve(here, "page.ts"), formats: ["iife"], name: "RemoteSmooth" },
    },
  });
  const outputs = (Array.isArray(built) ? built : [built]) as {
    output: { type: string; code?: string }[];
  }[];
  const chunk = outputs.flatMap((o) => o.output).find((o) => o.type === "chunk");
  if (!chunk?.code) throw new Error("no bundle");
  return chunk.code;
}

function chromePath(): string {
  const tried = [
    process.env.CHROME,
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    "/Applications/Chromium.app/Contents/MacOS/Chromium",
    "/usr/bin/google-chrome",
    "/usr/bin/chromium",
    "/usr/bin/chromium-browser",
  ];
  const found = tried.find((p) => p && existsSync(p));
  if (!found) throw new Error("no Chrome: set CHROME");
  return found;
}

type Cdp = {
  call: (method: string, params?: Record<string, unknown>) => Promise<Record<string, unknown>>;
  close: () => void;
};

async function cdp(url: string): Promise<Cdp> {
  const ws = new WebSocket(url);
  await new Promise((ok, fail) => {
    ws.onopen = ok;
    ws.onerror = fail;
  });
  let id = 0;
  const waiting = new Map<number, { ok: (v: never) => void; fail: (e: Error) => void }>();
  ws.onmessage = (m) => {
    const msg = JSON.parse(String(m.data));
    const w = waiting.get(msg.id);
    if (!w) return;
    waiting.delete(msg.id);
    if (msg.error) w.fail(new Error(JSON.stringify(msg.error)));
    else w.ok(msg.result);
  };
  return {
    call: (method, params = {}) =>
      new Promise((ok, fail) => {
        waiting.set(++id, { ok, fail });
        ws.send(JSON.stringify({ id, method, params }));
      }),
    close: () => ws.close(),
  };
}

async function evaluate(page: Cdp, expression: string): Promise<unknown> {
  const r = (await page.call("Runtime.evaluate", {
    expression,
    awaitPromise: true,
    returnByValue: true,
  })) as { result?: { value?: unknown }; exceptionDetails?: unknown };
  if (r.exceptionDetails) throw new Error(JSON.stringify(r.exceptionDetails));
  return r.result?.value;
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

// drive moves the mouse in circles for seconds, as a 500 Hz mouse would,
// clicking every half second and scrolling from the second to the third.
async function drive(page: Cdp, seconds: number): Promise<number> {
  const sent: Promise<unknown>[] = [];
  const mouse = (params: Record<string, unknown>) =>
    sent.push(page.call("Input.dispatchMouseEvent", params).catch(() => {}));
  const start = performance.now();
  let nextClick = 500;
  let nextWheel = 2000;
  for (;;) {
    const t = performance.now() - start;
    if (t >= seconds * 1000) break;
    const x = Math.round(400 + 200 * Math.cos(t / 300));
    const y = Math.round(300 + 200 * Math.sin(t / 300));
    if (t >= 2000 && t < 3000) {
      if (t >= nextWheel) {
        nextWheel += 8;
        mouse({ type: "mouseWheel", x: 400, y: 300, deltaX: 0, deltaY: 4 });
      }
    } else mouse({ type: "mouseMoved", x, y });
    if (t >= nextClick) {
      nextClick += 500;
      mouse({ type: "mousePressed", x, y, button: "left", buttons: 1, clickCount: 1 });
      mouse({ type: "mouseReleased", x, y, button: "left", buttons: 0, clickCount: 1 });
    }
    await sleep(2);
  }
  await Promise.all(sent);
  return sent.length;
}

const ms = (s: { p50: number; p95: number; max: number }) => `${s.p50} / ${s.p95} / ${s.max}`;

function table(results: {
  video: Record<string, unknown>[];
  input: Record<string, unknown>[];
}): string {
  const lines = [
    "## Video",
    "",
    "Delivery: fifo is in order, as over a connection; timers is a timer a piece, as first run.",
    "",
    "| seed | scenario | delivery | impl | encoded | lost packets | pieces | unshown | picture age p50/p95/mean ms | out of order | first picture ms | draws | extra draws | draw ms | draw latency p50/p95/max ms | shown latency p50/p95/max ms | stutters >100 ms | frozen ms | longest freeze ms | key requests | reopened | superseded | backlogs | stalls | watchdog reopens | decoder errors | last error |",
    "|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|",
  ];
  for (const r of results.video as Record<string, never>[])
    lines.push(
      `| ${r.seed} | ${r.scenario} | ${r.delivery} | ${r.impl} | ${r.encoded} | ${r.lostPackets} | ${r.pieces} | ${r.unshown} | ${r.ageMs.p50} / ${r.ageMs.p95} / ${r.ageMs.mean} | ${r.outOfOrder} | ${r.firstPictureMs} | ${r.draws} | ${r.extraDraws} | ${r.drawMainThreadMs} | ${ms(r.latencyMs)} | ${ms(r.shownLatencyMs)} | ${r.stutters} | ${r.frozenMs} | ${r.longestFreezeMs} | ${r.keyRequests} | ${r.reopened} | ${r.superseded} | ${r.backlogs} | ${r.stalls} | ${r.watchdogReopens} | ${r.decoderErrors} | ${r.lastError} |`,
    );
  lines.push(
    "",
    "## Input",
    "",
    "| seed | scenario | impl | dispatched | events | sent | bytes | lost packets | move latency p50/p95/max ms | click latency p50/p95/max ms | presses kept | scroll kept | last move kept | drained after ms |",
    "|---|---|---|---|---|---|---|---|---|---|---|---|---|---|",
  );
  for (const r of results.input as Record<string, never>[])
    lines.push(
      `| ${r.seed} | ${r.scenario} | ${r.impl} | ${r.dispatched} | ${r.events} | ${r.sent} | ${r.bytes} | ${r.lostPackets} | ${ms(r.moveLatencyMs)} | ${ms(r.clickLatencyMs)} | ${r.pressesKept} | ${r.scrollKept} | ${r.lastMoveKept} | ${r.drainedAfterMs} |`,
    );
  return `${lines.join("\n")}\n`;
}

async function main() {
  const code = await bundle();
  const html = `<!doctype html><meta charset="utf-8"><body style="margin:0;width:1200px;height:760px"><script>globalThis.benchErrors = []; addEventListener("error", (e) => benchErrors.push(String(e.message)));</script><script>${code}</script></body>`;
  const server = createServer((_, res) => {
    res.writeHead(200, { "content-type": "text/html" });
    res.end(html);
  });
  await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok));
  const port = (server.address() as { port: number }).port;
  const profile = mkdtempSync(join(tmpdir(), "remote-smooth-"));
  const chrome = spawn(
    chromePath(),
    [
      "--headless=new",
      "--remote-debugging-port=0",
      `--user-data-dir=${profile}`,
      "--no-first-run",
      "--no-default-browser-check",
      "--disable-background-timer-throttling",
      "--disable-renderer-backgrounding",
      "--disable-backgrounding-occluded-windows",
      "--window-size=1200,760",
      `http://127.0.0.1:${port}/`,
    ],
    { stdio: "ignore" },
  );
  try {
    const active = join(profile, "DevToolsActivePort");
    for (let i = 0; !existsSync(active) || !readFileSync(active, "utf8").includes("\n"); i++) {
      if (i > 300) throw new Error("Chrome did not start");
      await sleep(100);
    }
    const debugPort = readFileSync(active, "utf8").split("\n")[0];
    let target: { url: string; webSocketDebuggerUrl: string } | undefined;
    for (let i = 0; !target; i++) {
      if (i > 100) throw new Error("no page");
      const list = (await (await fetch(`http://127.0.0.1:${debugPort}/json/list`)).json()) as {
        type: string;
        url: string;
        webSocketDebuggerUrl: string;
      }[];
      target = list.find((t) => t.type === "page" && t.url.startsWith(`http://127.0.0.1:${port}`));
      if (!target) await sleep(100);
    }
    const page = await cdp(target.webSocketDebuggerUrl);
    for (let i = 0; (await evaluate(page, "typeof runVideoBench")) !== "function"; i++) {
      if (i > 100)
        throw new Error(
          `bench page did not load: ${JSON.stringify(await evaluate(page, "globalThis.benchErrors"))}`,
        );
      await sleep(100);
    }
    const runVideos = async (seed: number, delivery: string, scenarios: typeof video) =>
      (await evaluate(
        page,
        `runVideoBench(${JSON.stringify({ seed, video: scenarios, delivery })})`,
      )) as { userAgent: string; video: Record<string, unknown>[] };
    let userAgent = "";
    const videoResults: Record<string, unknown>[] = [];
    const inputResults: Record<string, unknown>[] = [];
    for (const seed of seeds) {
      const fifo = await runVideos(seed, "fifo", video);
      userAgent = fifo.userAgent;
      // As first run, a timer a piece, on the lossy link only.
      const timers = await runVideos(seed, "timers", [video[1] as (typeof video)[number]]);
      for (const r of [...fifo.video, ...timers.video]) videoResults.push({ seed, ...r });
      for (const s of input)
        for (const impl of ["old", "new"]) {
          await evaluate(
            page,
            `inputStart(${JSON.stringify(impl)}, ${JSON.stringify(s)}, ${seed})`,
          );
          const dispatched = await drive(page, 5);
          const r = (await evaluate(page, `inputFinish(${dispatched})`)) as Record<string, unknown>;
          inputResults.push({ seed, ...r });
        }
    }
    page.close();
    const results = { userAgent, seeds, video: videoResults, input: inputResults };
    mkdirSync(out, { recursive: true });
    writeFileSync(join(out, "remote-smooth.json"), `${JSON.stringify(results, null, 2)}\n`);
    const md = `# Remote page smoothness, old and new\n\n${userAgent}, seeds ${seeds.join(", ")}\n\n${table(results)}`;
    writeFileSync(join(out, "remote-smooth.md"), md);
    process.stdout.write(md);
    // A run that measured nothing, or on a link that lost nothing where it
    // should have, fails rather than reading as a good result.
    const lossy = (name: string) =>
      [...video, ...input].some((s) => s.name === name && s.link.loss > 0);
    const failures: string[] = [];
    for (const r of inputResults as Record<string, never>[]) {
      const at = `${r.impl} in ${r.scenario}, seed ${r.seed}`;
      if (r.moveLatencyMs.n === 0 || r.clickLatencyMs.n === 0)
        failures.push(`no input came, ${at}`);
      if (lossy(r.scenario) && r.lostPackets === 0) failures.push(`the link lost nothing, ${at}`);
      if (r.impl === "new" && !(r.pressesKept && r.scrollKept && r.lastMoveKept))
        failures.push(`input lost, ${at}`);
    }
    for (const r of videoResults as Record<string, never>[]) {
      const at = `${r.impl} in ${r.scenario}, ${r.delivery}, seed ${r.seed}`;
      if (r.draws === 0) failures.push(`drew nothing, ${at}`);
      if (lossy(r.scenario) && r.lostPackets === 0) failures.push(`the link lost nothing, ${at}`);
      if (r.impl !== "new" || r.delivery !== "fifo") continue;
      if (r.extraDraws > 0) failures.push(`drew twice a frame, ${at}`);
      if (r.decoderErrors > 0) failures.push(`the decoder failed: ${r.lastError}, ${at}`);
      // The watchdog asks for a key piece after 5 s: stuck no longer than that and its way back.
      if (r.longestFreezeMs > 7000) failures.push(`stayed stuck, ${at}`);
    }
    if (failures.length) throw new Error(failures.join("; "));
  } finally {
    chrome.kill();
    server.close();
    await sleep(300);
    rmSync(profile, { recursive: true, force: true });
  }
}

await main();
