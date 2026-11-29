import { create } from "@bufbuild/protobuf";
import { AskSchema, MessageStatus } from "@vandra/app";
import { expect, test } from "vitest";
import { askCalls, callState, taskNews } from "./backgroundTasks.ts";
import type { Entry, TaskNews } from "./model.ts";
import type { Row } from "./turns.ts";

const note = (id: string, call: string, status: TaskNews["status"], task = "t"): Entry => ({
  kind: "task",
  id,
  live: false,
  task,
  call,
  status,
  summary: id,
  result: "",
  event: "",
  tokens: 0,
  toolUses: 0,
  durationMs: 0,
});
const turn = (...entries: Entry[]) =>
  ({ kind: "turn", id: "x", state: "done", entries }) as unknown as Row;

test("a call runs while the Node says so, then stands as news of its end says", () => {
  const news = taskNews([
    turn(note("a1", "c1", "running")),
    turn(note("a2", "c1", "done"), note("b1", "c2", "failed")),
    turn(note("a3", "c1", "running"), note("w", "c4", "running"), note("n", "", "done")),
  ]);
  const at = (running: string[]) => ({
    running: new Set(running),
    news,
    asks: new Map(),
    sending: new Map(),
  });
  expect(news.get("c1")?.summary).toBe("a2");
  expect(callState(at([]), "c1", "running")).toBe("done");
  expect(callState(at([]), "c2", "done")).toBe("error");
  // Gone with no news of its end, as with its process: as its call was.
  expect(callState(at([]), "c3", "done")).toBe("done");
  expect(callState(at([]), "c4", "done")).toBe("done");
  expect(callState(at(["c3"]), "c3", "done")).toBe("running");
  expect(news.has("")).toBe(false);
});

test("an ask stands by the call that sent it, with whom it asked, as the Node says", () => {
  const target = { uri: "vandra://s/1", title: "Review" };
  const sending = askCalls([
    create(AskSchema, { message: "m1", call: "c1", status: MessageStatus.DELIVERED, target }),
    create(AskSchema, { message: "m2", call: "c2", status: MessageStatus.REPLIED }),
    create(AskSchema, { message: "m3", status: MessageStatus.QUEUED }),
  ]);
  expect(sending.get("c1")).toMatchObject({ status: "working", target: { uri: "vandra://s/1" } });
  expect(sending.get("c2")).toEqual({ status: "replied" });
  expect(sending.size).toBe(2);
});
