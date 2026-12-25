import { create, toBinary } from "@bufbuild/protobuf";
import { Failure } from "@openvandra/keywire/state";
import {
  API,
  LinkPromptSchema,
  PromptClosingSchema,
  PromptOutcome,
  PromptSchema,
} from "@vandra/app";
import { expect, it } from "vitest";
import { linkRefused, openable, shownLink, stillOffered, timeLeft, wonLink } from "./linkPrompt.ts";

const me = "0a0b";
const link = (id: string, session: string, expiresMs: number, by?: number[], atMs = 0) =>
  create(PromptSchema, {
    id,
    sessionId: session,
    expiresMs: BigInt(expiresMs),
    kind: {
      case: "link",
      value: create(LinkPromptSchema, { url: "https://example.com", host: "example.com" }),
    },
    ...(by
      ? {
          closed: create(PromptClosingSchema, {
            outcome: PromptOutcome.ANSWERED,
            action: "open",
            by: Uint8Array.from(by),
            atMs: BigInt(atMs),
          }),
        }
      : {}),
  });

it("shows a session's pending link, and one only the device that won opening it", () => {
  const none = new Set<string>();
  const others = [link("a", "s1", 5000, [1]), link("b", "s2", 2000), link("c", "s1", 2000)];
  expect(shownLink(others, "s1", me, none)?.id).toBe("c");
  expect(shownLink(others.slice(0, 2), "s1", me, none)).toBeUndefined();
  const mine = [link("d", "s1", 500, [10, 11])];
  expect(shownLink(mine, "s1", me, none)?.id).toBe("d");
  expect(shownLink(mine, "s1", me, new Set(["d"]))).toBeUndefined();
  // A link offered now comes before one opened earlier, whatever the order.
  expect(shownLink([...mine, link("e", "s1", 9000)], "s1", me, none)?.id).toBe("e");
  // Of links this device won, the latest, whatever the order.
  const later = link("f", "s1", 900, [10, 11], 2);
  expect(shownLink([later, link("g", "s1", 800, [10, 11], 1)], "s1", me, none)?.id).toBe("f");
  expect(shownLink([link("g", "s1", 800, [10, 11], 1), later], "s1", me, none)?.id).toBe("f");
});

it("keeps a pending link shown whatever the device's clock says", () => {
  // The Node gave a minute; this device's clock runs 90 s ahead of it.
  const nodeNow = 1_000_000;
  const fresh = link("i", "s1", nodeNow + 60_000);
  const deviceNow = nodeNow + 90_000;
  expect(shownLink([fresh], "s1", me, new Set())?.id).toBe("i");
  expect(timeLeft(fresh.expiresMs, deviceNow)).toBe("0:00");
});

it("counts down and stops at zero", () => {
  expect(timeLeft(65_500n, 0)).toBe("1:06");
  expect(timeLeft(1n, 10)).toBe("0:00");
});

it("opens only web addresses on the host shown", () => {
  expect(openable("https://example.com/a", "example.com")).toBe("https://example.com/a");
  expect(openable("https://example.com:443/a", "example.com")).toBe("https://example.com/a");
  expect(openable("http://[::1]:8080/", "[::1]:8080")).toBe("http://[::1]:8080/");
  expect(openable("https://evil.example/a", "example.com")).toBeUndefined();
  // A port not shown is not opened.
  expect(openable("https://example.com:8443/a", "example.com")).toBeUndefined();
  expect(openable("http://[::1]:8080/", "::1")).toBeUndefined();
  expect(openable("javascript:alert(1)", "")).toBeUndefined();
  expect(openable("not a url", "")).toBeUndefined();
});

it("withholds the destination after a rejected or withdrawn answer", () => {
  const offered = link("a", "s1", 1000);
  expect(wonLink(offered, me)).toBeUndefined();
  expect(wonLink(link("a", "s1", 1000, [1]), me)).toBeUndefined();
  const mine = link("a", "s1", 1000, [10, 11]);
  expect(wonLink(mine, me)).toBe("https://example.com/");
  mine.closed!.action = "dismiss";
  expect(wonLink(mine, me)).toBeUndefined();
  mine.closed!.action = "open";
  mine.closed!.outcome = PromptOutcome.EXPIRED;
  expect(wonLink(mine, me)).toBeUndefined();
});

it("stops retries on a final refusal while a dropped connection remains retryable", () => {
  expect(linkRefused(new Failure("expired", "expired"))).toBe(true);
  expect(linkRefused(new Failure("closed", "withdrawn"))).toBe(true);
  expect(linkRefused(new Failure("unavailable", "offline"))).toBe(false);
  expect(linkRefused(new Error("disconnected"))).toBe(false);
});

it("at zero only the same pending offer on the Node can re-enable an answer", async () => {
  const check = new AbortController();
  const pending = link("a", "s1", 1_000);
  const other = link("b", "s1", 3_000);
  const closed = link("a", "s1", 1_000, [10, 11]);
  closed.closed!.outcome = PromptOutcome.EXPIRED;
  const confirm = (...offers: (typeof pending)[]) =>
    stillOffered(
      {
        query: async () =>
          toBinary(
            API.promptList.output,
            create(API.promptList.output, {
              prompts: offers.map((prompt) => ({ prompt })),
            }),
          ),
      },
      "s1",
      "a",
      check.signal,
    );
  expect(await confirm(other, closed)).toBe(false);
  expect(await confirm(other)).toBe(false);
  expect(await confirm(pending)).toBe(true);
});
