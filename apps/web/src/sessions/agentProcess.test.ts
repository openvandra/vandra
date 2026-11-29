import type { Row } from "@bowl42/keywire/state";
import { create, toBinary } from "@bufbuild/protobuf";
import { AgentProcessSchema } from "@vandra/app";
import { expect, test } from "vitest";
import { heaviestFirst, memoryText } from "./agentProcess.ts";

const row = (id: string, rss: bigint): Row => ({
  id,
  version: 1n,
  deleted: false,
  data: toBinary(AgentProcessSchema, create(AgentProcessSchema, { rssBytes: rss, startedMs: 1n })),
});

test("the heaviest processes come first, past the range of a number", () => {
  const big = 2n ** 60n;
  const got = heaviestFirst([row("a", 10n), row("b", big + 1n), row("c", big)]);
  expect(got.map((r) => r.session)).toEqual(["b", "c", "a"]);
});

test("memory is in megabytes below a gigabyte, then in gigabytes", () => {
  expect(memoryText(300n * 2n ** 20n, "en")).toBe("300 MB");
  expect(memoryText(1536n * 2n ** 20n, "en")).toBe("1.5 GB");
});
