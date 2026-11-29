import { create } from "@bufbuild/protobuf";
import {
  AskSchema,
  BackgroundTaskSchema,
  MessageStatus,
  SessionSchema,
  ToolKind,
} from "@vandra/app";
import { expect, test } from "vitest";
import { backgroundWork, workCount } from "./backgroundWork.ts";

test("lists what the Node says the conversation has going", () => {
  const target = { uri: "vandra://s/1", title: "Review" };
  const w = backgroundWork(
    create(SessionSchema, {
      background: [
        create(BackgroundTaskSchema, {
          call: "sub",
          title: "Explore",
          kind: ToolKind.DELEGATE,
          sinceMs: 1000n,
        }),
        create(BackgroundTaskSchema, {
          call: "cmd",
          task: "b1",
          title: "sleep 9",
          kind: ToolKind.EXECUTE,
        }),
      ],
      asks: [
        create(AskSchema, {
          message: "m1",
          target,
          sinceMs: 2000n,
          status: MessageStatus.DELIVERED,
        }),
        create(AskSchema, { message: "m0", target, status: MessageStatus.REPLIED }),
        create(AskSchema, {
          message: "m2",
          target: { uri: "vandra://s/2" },
          started: true,
          status: MessageStatus.QUEUED,
        }),
      ],
    }),
  );
  expect(w.subagents).toEqual([
    { id: "sub", title: "Explore", since: 1000 },
    { id: "m2", title: "vandra://s/2", uri: "vandra://s/2" },
  ]);
  expect(w.waiting).toEqual([{ id: "m1", title: "Review", uri: "vandra://s/1", since: 2000 }]);
  expect(w.commands).toEqual([{ id: "cmd", title: "sleep 9", task: "b1" }]);
  expect(workCount(w)).toBe(4);
});
