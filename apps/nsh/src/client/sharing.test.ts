import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { ReachSchema, ShareLevel } from "@vandra/app";
import { expect, test } from "nsh/test";
import { answering } from "../fixture-remote.ts";
import { SharingClient } from "./sharing.ts";

test("sharing subscriptions stay bounded and detach on navigation or Node change", () => {
  let active = 0;
  let peak = 0;
  const remote = {
    mirror: () => {
      active++;
      peak = Math.max(peak, active);
      return {
        rows: () => [],
        close: () => {
          active--;
        },
      };
    },
  } as unknown as Remote;
  const client = new SharingClient();
  client.attach(remote, "one");
  client.select(true);
  client.select(true);
  expect(peak).toBe(4);
  client.attach(remote, "two");
  expect(active).toBe(4);
  client.select(false);
  expect(active).toBe(0);
  client.attach(undefined);
  expect(active).toBe(0);
});

test("invalid sharing scope and expiry never reach the Node", async () => {
  let asked = 0;
  const remote = {
    ...answering(async () => {
      asked++;
      return new Uint8Array();
    }),
  } as unknown as Remote;
  const client = new SharingClient();
  client.attach(remote, "one", create(ReachSchema), "http://127.0.0.1:7999");
  await expect(
    client.create("session", "Synthetic", [], {
      level: ShareLevel.MANAGE,
      expiresMs: 0n,
      scope: { kind: "whole" },
      review: false,
    }),
  ).rejects.toThrow();
  expect(() =>
    client.create("session", "Synthetic", [], {
      level: ShareLevel.VIEW,
      expiresMs: 0n,
      scope: { kind: "pick", ids: ["missing"] },
      review: false,
    }),
  ).toThrow();
  expect(asked).toBe(0);
});
