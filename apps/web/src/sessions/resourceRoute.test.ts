import { encode, newId } from "@vandra/app";
import { expect, test } from "vitest";
import { resourceRoute } from "./resourceRoute.ts";

const network = new Uint8Array(32).fill(1);
const node = "ab".repeat(16);
const nodes = [{ node, key: "cd".repeat(32) }];
const at = { network: encode(network), node: encode(new Uint8Array(16).fill(0xab)) };

test("a session's link, or one in it, opens its conversation on its Node", () => {
  const session = newId();
  for (const uri of [
    { kind: "session" as const, ...at, session },
    { kind: "message" as const, ...at, session, message: newId() },
  ])
    expect(resourceRoute(uri, network, nodes)).toEqual({
      kind: "conversation",
      id: session,
      node: nodes[0]!.key,
    });
  expect(resourceRoute({ kind: "agent", ...at, agent: "codex" }, network, nodes)).toEqual({
    kind: "new",
    node: nodes[0]!.key,
  });
});

test("a link of another Network, or a Node this device lacks, opens nothing", () => {
  const other = { kind: "node" as const, ...at, network: encode(new Uint8Array(32).fill(2)) };
  expect(resourceRoute(other, network, nodes)).toBe("elsewhere");
  expect(resourceRoute({ kind: "node", ...at, node: newId() }, network, nodes)).toBeUndefined();
});
