import { expect, test } from "vitest";
import { scopeOf, tokenExpiry, tokenScope } from "./accessTokens.ts";

test("a token always ends, within a year", () => {
  const now = 1_000_000;
  expect(tokenExpiry("30", now)).toBe(BigInt(now + 30 * 86_400_000));
  for (const bad of ["", "0", "-1", "1.5", "366", "never"])
    expect(tokenExpiry(bad, now)).toBeNull();
});

test("a project or session scope needs what it names", () => {
  expect(tokenScope("project", "src")).toBeNull();
  expect(tokenScope("session", " ")).toBeNull();
  expect(scopeOf(tokenScope("project", "/home/a/p")!)).toEqual({
    kind: "project",
    target: "/home/a/p",
  });
  expect(scopeOf(tokenScope("network", "ignored")!)).toEqual({ kind: "network", target: "" });
});
