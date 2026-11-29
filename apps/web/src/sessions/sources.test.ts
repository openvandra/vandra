import { ToolKind } from "@vandra/app";
import { expect, it } from "vitest";
import type { Entry } from "./model.ts";
import { sources } from "./sources.ts";

const call = (input: string, error = false, toolKind = ToolKind.FETCH): Entry =>
  ({
    kind: "tool",
    id: input,
    callId: input,
    tool: "fetch",
    title: "",
    toolKind,
    input,
    inputTruncated: false,
    changes: [],
    result: { error, output: "", truncated: false, images: [] },
    ended: true,
    live: false,
  }) as Entry;

it("lists each site a turn read a page of once, at the first page read there", () => {
  expect(
    sources([
      call('{"query":"synthetic search"}'),
      call('{"url":"https://docs.example.com/a"}'),
      call('{"url":"https://other.example.org/b"}'),
      call('{"url":"https://docs.example.com/c"}'),
    ]),
  ).toEqual([
    { host: "docs.example.com", url: "https://docs.example.com/a" },
    { host: "other.example.org", url: "https://other.example.org/b" },
  ]);
});

it("leaves out pages that failed, other tools, and addresses that are not web pages", () => {
  expect(
    sources([
      call('{"url":"https://failed.example.com/"}', true),
      call('{"url":"https://read.example.com/"}', false, ToolKind.READ),
      call('{"url":"javascript:alert(1)"}'),
      call('{"url":"file:///etc/hosts"}'),
      call("not json"),
    ]),
  ).toEqual([]);
});
