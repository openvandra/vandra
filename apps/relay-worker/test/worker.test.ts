import { afterAll, expect, test } from "vitest";
import { startWorker } from "./start-worker.ts";

const origin = "https://page.example";
const worker = await startWorker({
  DISCOVERY_ORIGINS: origin,
  DEPLOYMENT: "0123456789abcdef-fedcba9876543210",
});
const http = worker.url.replace(/^ws/, "http");
afterAll(() => worker.harness.close());

test("the deployed entry routes a Network dial to its Durable Object", async () => {
  const socket = new WebSocket(`${worker.url}${"11".repeat(32)}`, "keywire.v1");
  await new Promise((resolve, reject) => {
    socket.onopen = resolve;
    socket.onerror = reject;
  });
  const received: unknown[] = [];
  socket.onmessage = (event) => received.push(event.data);
  const closed = new Promise((resolve) => {
    socket.onclose = resolve;
  });
  // A handshake for another Network must close without an answer.
  socket.send(Uint8Array.of(1, 4, ...new Uint8Array(32).fill(0x22), ...new Uint8Array(32)));
  await closed;
  expect(received).toEqual([]);
});

test("the deployed entry answers health and routes discovery to its Durable Object", async () => {
  const health = await fetch(`${http}healthz`);
  expect(health.status).toBe(200);
  expect(await health.json()).toEqual({
    ok: true,
    deployment: "0123456789abcdef-fedcba9876543210",
  });
  const nearby = await fetch(`${http}nearby`, { headers: { Origin: origin } });
  expect(nearby.status).toBe(200);
  expect(nearby.headers.get("Access-Control-Allow-Origin")).toBe(origin);
  expect(await nearby.json()).toEqual([]);
  const other = await fetch(`${http}nearby`, { headers: { Origin: "https://other.example" } });
  expect(other.headers.get("Access-Control-Allow-Origin")).toBeNull();
  await other.body?.cancel();
  const missing = await fetch(`${http}reach`, { method: "POST", body: '{"code":"22222222"}' });
  expect(missing.status).toBe(404);
  await missing.body?.cancel();
});

test("a misconfigured deployment serves nothing, including health", async () => {
  const invalid = await startWorker({ DISCOVERY_ORIGINS: `${origin}/` });
  try {
    const health = await fetch(`${invalid.url.replace(/^ws/, "http")}healthz`);
    expect(health.status).toBe(500);
    expect(await health.text()).toContain("DISCOVERY_ORIGINS");
  } finally {
    await invalid.harness.close();
  }
});
