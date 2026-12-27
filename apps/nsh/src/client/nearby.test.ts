import { expect, test } from "nsh/test";
import { nearbyTarget, parseNearby } from "./nearby.ts";

const advert = {
  v: "1",
  net: "ab".repeat(32),
  key: "cd".repeat(32),
  name: "Synthetic Node",
  network: "Synthetic Network",
  resolved: "169.254.12.5",
  port: "7979",
};
test("nearby advertisements bind a private endpoint to validated Network and Node keys", () => {
  const nodes = parseNearby(JSON.stringify([advert, advert]));
  expect(nodes.length).toBe(1);
  const target = nearbyTarget(nodes[0]);
  expect(target.url).toBe("ws://169.254.12.5:7979/ws");
  expect(target.network.length).toBe(32);
  expect(target.secret).toBeUndefined();
  expect(
    parseNearby(JSON.stringify([{ ...advert, resolved: "203.0.113.1", addrs: "169.254.1.2" }]))[0]
      .address,
  ).toBe("169.254.1.2:7979");
});
test("discovery rejects oversized data and does not trust public addresses or invalid keys", () => {
  expect(() => parseNearby(" ".repeat(65537))).toThrow();
  expect(() => parseNearby(JSON.stringify(Array(65).fill(advert)))).toThrow();
  for (const invalid of [
    { key: "bad" },
    { resolved: "127.0.0.1" },
    { resolved: "203.0.113.1" },
    { port: "70000" },
    { v: "2" },
  ])
    expect(parseNearby(JSON.stringify([{ ...advert, ...invalid }]))).toEqual([]);
  const node = parseNearby(JSON.stringify([advert]))[0];
  for (const address of ["127.0.0.1:7979", "192.0.2.2:7979"])
    expect(() => nearbyTarget({ ...node, address })).toThrow();
  for (const address of [
    `${advert.resolved}:80/path`,
    `${advert.resolved}:80:90`,
    `${advert.resolved}:0`,
  ])
    expect(() => nearbyTarget({ ...node, address })).toThrow();
});
