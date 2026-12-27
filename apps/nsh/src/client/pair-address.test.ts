import { expect, test } from "nsh/test";
import { addressTarget, PasswordRequired } from "./pair-address.ts";

test("typed addresses require explicit valid endpoints and bound discovery responses", async () => {
  const original = globalThis.fetch;
  let calls = 0;
  globalThis.fetch = async () => {
    calls++;
    return new Response(
      JSON.stringify({
        vandra: "node",
        node: {
          key: "12".repeat(32),
          network: "34".repeat(32),
          name: "Synthetic Node",
        },
      }),
    );
  };
  try {
    const target = await addressTarget("127.0.0.1:17979", "macos");
    expect(target.url).toBe("ws://127.0.0.1:17979/ws");
    expect(target.node.length).toBe(32);
    for (const address of ["http://user:pass@127.0.0.1:17979", "http://127.0.0.1:17979?token=x"]) {
      let refused = false;
      try {
        await addressTarget(address, "macos");
      } catch {
        refused = true;
      }
      expect(refused).toBe(true);
    }
    const remote = await addressTarget("https://node.example.test", "macos");
    expect(remote.url).toBe("wss://node.example.test/ws");
    expect(remote.passwordLoopback).toBe(false);
    expect(calls).toBe(2);
    for (const body of [
      "x".repeat(65537),
      JSON.stringify({ vandra: "node" }),
      JSON.stringify({ vandra: "node", node: { key: "bad", network: "bad", name: "Invalid" } }),
    ]) {
      globalThis.fetch = async () => new Response(body);
      let refused = false;
      try {
        await addressTarget("127.0.0.1:17979", "macos");
      } catch {
        refused = true;
      }
      expect(refused).toBe(true);
    }
  } finally {
    globalThis.fetch = original;
  }
});

test("password discovery requests a transient bounded secret only when required", async () => {
  const original = globalThis.fetch;
  let passwordEnabled = true;
  globalThis.fetch = async () =>
    new Response(
      JSON.stringify({
        vandra: "node",
        node: {
          key: "12".repeat(32),
          network: "34".repeat(32),
          name: "Synthetic Node",
          ...(passwordEnabled ? { password: true } : {}),
        },
      }),
    );
  try {
    let required = false;
    try {
      await addressTarget("127.0.0.1:17979", "macos");
    } catch (error) {
      required = error instanceof PasswordRequired;
    }
    expect(required).toBe(true);
    const target = await addressTarget("127.0.0.1:17979", "macos", "synthetic-password");
    expect(JSON.parse(new TextDecoder().decode(target.data)).password).toBe("synthetic-password");
    expect(target.passwordLoopback).toBe(true);
    let refused = false;
    try {
      await addressTarget("127.0.0.1:17979", "macos", "x".repeat(129));
    } catch {
      refused = true;
    }
    expect(refused).toBe(true);
    passwordEnabled = false;
    const ordinary = await addressTarget("127.0.0.1:17979", "macos", "synthetic-password");
    expect(JSON.parse(new TextDecoder().decode(ordinary.data)).password).toBe(undefined);
    expect(ordinary.passwordLoopback).toBe(false);
  } finally {
    globalThis.fetch = original;
  }
});
