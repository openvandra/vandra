import { ToolKind } from "@vandra/app";
import { expect, it } from "vitest";
import type { Entry } from "./model.ts";
import { callPlace } from "./revealCall.ts";
import type { Row } from "./turns.ts";

const say = (id: string, text: string): Entry => ({
  kind: "message",
  role: "agent",
  id,
  text,
  live: false,
});
const delegate: Entry = {
  kind: "tool",
  id: "call-item",
  callId: "toolu_1",
  tool: "Agent",
  title: "Look into it",
  toolKind: ToolKind.DELEGATE,
  live: false,
} as Entry;

it("finds the turn a call is in and the folds that show it, its own last", () => {
  const rows: Row[] = [
    {
      kind: "turn",
      id: "t1",
      state: "done",
      entries: [say("a", "before"), delegate, say("b", "done")],
    },
  ] as Row[];
  const place = callPlace(rows, "toolu_1");
  expect(place?.row).toBe("t1");
  expect(place?.part).toBe("call-item");
  expect(place?.folds.at(-1)).toBe("call-item");
  expect(place?.folds.length).toBeGreaterThan(1);
  expect(callPlace(rows, "toolu_other")).toBeUndefined();
});
