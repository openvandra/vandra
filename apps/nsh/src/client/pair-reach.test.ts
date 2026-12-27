import { expect, test } from "nsh/test";
import { PasswordRequired } from "./pair-address.ts";
import { reachTarget } from "./pair-reach.ts";

const relay = "ws://127.0.0.1:17979/";
const answer = (password: boolean) =>
  new Response(
    JSON.stringify({
      network: "12".repeat(32),
      node: "34".repeat(16),
      key: "56".repeat(32),
      name: "Synthetic Node",
      networkName: "Synthetic Network",
      info: password ? "eyJwYXNzd29yZCI6dHJ1ZX0" : "",
    }),
  );

test("reach pairing uses the selected relay and keeps passwords out of discovery", async () => {
  let requests = 0;
  const fetcher: typeof fetch = async (url, init) => {
    requests++;
    expect(String(url)).toBe("http://127.0.0.1:17979/reach");
    expect(init?.body).toBe(JSON.stringify({ code: "ABCD2345" }));
    return answer(true);
  };
  let required = false;
  try {
    await reachTarget(relay, "abcd-2345", "macos", undefined, { fetch: fetcher });
  } catch (error) {
    required = error instanceof PasswordRequired;
  }
  expect(required).toBe(true);
  const target = await reachTarget(relay, "abcd-2345", "macos", "synthetic-secret", {
    fetch: fetcher,
  });
  expect(target.relay?.url).toBe(relay);
  expect(target.relay?.node.length).toBe(16);
  expect(target.url).toBeUndefined();
  expect(JSON.parse(new TextDecoder().decode(target.data)).password).toBe("synthetic-secret");
  expect(requests).toBe(2);
});

test("reach pairing rejects malformed input before contacting a relay", async () => {
  let calls = 0;
  const fetcher: typeof fetch = async () => {
    calls++;
    return answer(false);
  };
  for (const [url, code, password] of [
    ["ws://user:secret@127.0.0.1", "ABCD2345", ""],
    [relay, "bad", ""],
    [relay, "ABCD2345", "x".repeat(129)],
  ]) {
    let refused = false;
    try {
      await reachTarget(url, code, "macos", password, { fetch: fetcher });
    } catch {
      refused = true;
    }
    expect(refused).toBe(true);
  }
  expect(calls).toBe(0);
  for (const response of [
    new Response("", { status: 404 }),
    new Response("x".repeat(65537)),
    new Response("{}"),
  ]) {
    let refused = false;
    try {
      await reachTarget(relay, "ABCD2345", "macos", undefined, { fetch: async () => response });
    } catch {
      refused = true;
    }
    expect(refused).toBe(true);
  }
});

test("reach lookup cancellation reaches the pending request", async () => {
  const controller = new AbortController();
  let started = false;
  const pending = reachTarget(relay, "ABCD2345", "macos", undefined, {
    signal: controller.signal,
    fetch: async (_url, options) =>
      new Promise<Response>((_resolve, reject) => {
        started = true;
        options?.signal?.addEventListener("abort", () => reject(new Error("cancelled")), {
          once: true,
        });
      }),
  });
  expect(started).toBe(true);
  controller.abort();
  let cancelled = false;
  try {
    await pending;
  } catch {
    cancelled = true;
  }
  expect(cancelled).toBe(true);
});
