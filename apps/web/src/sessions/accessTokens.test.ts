import { create } from "@bufbuild/protobuf";
import { TokenSchema } from "@vandra/app";
import { expect, test } from "vitest";
import { mergeTokens, scopeOf, tokenExpiry, tokenScope } from "./accessTokens.ts";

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
    node: "",
  });
  expect(scopeOf(tokenScope("network", "ignored")!)).toEqual({
    kind: "network",
    target: "",
    node: "",
  });
});

test("each machine's copy of a token is listed once, with its latest use", () => {
  const token = (id: string, created: number, used: number) =>
    create(TokenSchema, { id, createdMs: BigInt(created), lastUsedMs: BigInt(used) });
  const merged = mergeTokens([[token("a", 1, 5), token("b", 2, 0)], [token("a", 1, 9)], []]);
  expect(merged.map((t) => [t.id, t.lastUsedMs])).toEqual([
    ["b", 0n],
    ["a", 9n],
  ]);
});
