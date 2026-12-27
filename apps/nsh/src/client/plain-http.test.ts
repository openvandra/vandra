import { expect, test } from "nsh/test";
import { addressTarget } from "./pair-address.ts";
import { reachTarget } from "./pair-reach.ts";
import { checkPlainHttp } from "./plain-http.ts";

const refused = (address: string, policy: "android" | "ios" | "macos" = "android") => {
  try {
    checkPlainHttp(new URL(address), policy);
    return false;
  } catch {
    return true;
  }
};

// Synthetic hosts at both ends of each private network range.
const privateHosts = [
  [10, 0, 0, 1],
  [10, 255, 255, 254],
  [172, 16, 0, 1],
  [172, 31, 255, 254],
  [192, 168, 0, 1],
  [192, 168, 255, 254],
].map((octets) => octets.join("."));

test("Android speaks plain HTTP only to local hosts", () => {
  for (const host of [
    "127.0.0.1:7878",
    "localhost:7878",
    "[::1]:7878",
    ...privateHosts,
    "169.254.3.4",
    "100.64.0.1",
    "100.127.255.254",
    "[fd00::1]",
    "[fe80::1]",
  ])
    expect(refused(`http://${host}`)).toBe(false);
  for (const host of [
    "203.0.113.7",
    "172.15.0.1",
    "172.32.0.1",
    "192.169.0.1",
    "100.63.255.255",
    "100.128.0.1",
    "010.0.0.1",
    "[2001:db8::1]",
    "[::ffff:203.0.113.7]",
    "node.example.test",
    `${privateHosts[0]}.example.test`,
    `${privateHosts[4]}.local.example.test`,
    "Studio.local:7878",
    "local",
    "notlocal",
  ])
    expect(refused(`http://${host}`)).toBe(true);
  expect(refused("https://node.example.test")).toBe(false);
  expect(refused("http://node.example.test", "ios")).toBe(false);
  expect(refused("http://node.example.test", "macos")).toBe(false);
});

test("a public address is refused before any request leaves an Android device", async () => {
  const original = globalThis.fetch;
  let calls = 0;
  const fetcher = async () => {
    calls++;
    return new Response("{}");
  };
  globalThis.fetch = fetcher;
  const message = async (attempt: Promise<unknown>) =>
    attempt.then(
      () => "",
      (cause) => String(cause),
    );
  try {
    expect(await message(addressTarget("node.example.test:7878", "android"))).toContain("https://");
    expect(
      await message(
        reachTarget("ws://relay.example.test/", "ABCD2345", "android", undefined, {
          fetch: fetcher,
        }),
      ),
    ).toContain("wss://");
    // The lookup would carry the relay code to whatever this name resolves to.
    expect(
      await message(
        reachTarget("ws://relay.local/", "ABCD2345", "android", undefined, { fetch: fetcher }),
      ),
    ).toContain("local IP addresses");
    expect(calls).toBe(0);
    await message(addressTarget(`${privateHosts[4]}:7878`, "android"));
    await message(addressTarget("https://node.example.test", "android"));
    expect(calls).toBe(2);
  } finally {
    globalThis.fetch = original;
  }
});
