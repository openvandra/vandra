import { expect, test } from "nsh/test";
import { pairingTarget } from "./invite.ts";

const invite =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/invites/fausukzmfuxc6mbrgiztinjwg4#key=mrswmz3infvgw3dnnzxxa4lson2hk5txpb4xu634pv7h7aebqkbq&secret=zde4vs6mzxhm7ugr2lj5jvow27mntww33to55x7a4hrohzhf43tq&at=";

test("pairing requires a complete invite", () => {
  const local = invite + encodeURIComponent("http://127.0.0.1:17879");
  expect(pairingTarget(local).url).toBe("ws://127.0.0.1:17879/ws");
  expect(() => pairingTarget(local.replace(/&secret=[^&]+/, ""))).toThrow();
  expect(() => pairingTarget("not an invite")).toThrow();
});

test("desktop and iOS accept explicit LAN and secure remote links", () => {
  for (const origin of ["http://192.0.2.1:7878", "https://node.example.test"]) {
    const link = invite + encodeURIComponent(origin);
    expect(pairingTarget(link, "ios").url).toBe(`${origin.replace(/^http/, "ws")}/ws`);
    expect(pairingTarget(link).url).toBe(`${origin.replace(/^http/, "ws")}/ws`);
  }
  for (const origin of [
    "ftp://node.example.test",
    "http://name:password@node.example.test",
    "http://node.example.test?bad=1",
  ]) {
    expect(() => pairingTarget(invite + encodeURIComponent(origin), "ios")).toThrow();
  }
});

test("desktop and iOS preserve explicit relay addresses and targets", () => {
  const link = `${invite}https%3A%2F%2Fnode.example.test&via=wss%3A%2F%2Frelay.example.test%2F&relay=fausukzmfuxc6mbrgiztinjwg4`;
  const target = pairingTarget(link, "ios");
  expect(target.url).toBe(undefined);
  expect(target.relay?.url).toBe("wss://relay.example.test/");
  expect(target.relay?.node.length).toBe(16);
  expect(pairingTarget(link).relay?.url).toBe(target.relay?.url);
});

test("a pairing device reports its own system to the Node", () => {
  const link = invite + encodeURIComponent("http://192.0.2.1:7878");
  const os = (policy?: "macos" | "ios" | "android") =>
    JSON.parse(new TextDecoder().decode(pairingTarget(link, policy).data)).os;
  expect(os("android")).toBe("android");
  expect(os("ios")).toBe("ios");
  expect(os()).toBe("macos");
});
