import { create, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import { LiveEntrySchema, LiveItems } from "@vandra/app";
import { expect, test } from "nsh/test";
import { captureText, type LiveText, liveText } from "./live-text.ts";

test("interleaved thought and output buffers notify only their own readers and retire on replacement", () => {
  const dirty = new Set<LiveText>();
  const items = new LiveItems((i) => captureText(i, dirty));
  const send = (...changes: MessageInitShape<typeof LiveEntrySchema>["change"][]) =>
    items.apply(
      changes.map((change) => toBinary(LiveEntrySchema, create(LiveEntrySchema, { change }))),
    );
  const tool = (running: boolean, output: string) => ({
    case: "whole" as const,
    value: { id: "command", kind: { case: "toolResult" as const, value: { output, running } } },
  });
  const append = (id: string, from: bigint, text: string) => ({
    case: "append" as const,
    value: { id, from, text },
  });
  expect(
    send(tool(true, "Hi"), {
      case: "whole",
      value: { id: "thought", kind: { case: "reasoning", value: { text: "中" } } },
    }),
  ).toBe(true);
  const [command, thought] = items.items();
  const before = items.revision;
  let calls = 0;
  const stop = liveText(command.kind.value)!.subscribe(() => calls++);
  expect(
    send(append("command", 2n, "🌱"), append("thought", 3n, "?"), append("command", 6n, "!")),
  ).toBe(true);
  expect(items.revision).toBe(before);
  expect(dirty.size).toBe(2);
  for (const source of dirty) source.notify();
  expect(calls).toBe(1);
  expect(command.kind.case === "toolResult" && command.kind.value.output).toBe("Hi🌱!");
  expect(thought.kind.case === "reasoning" && thought.kind.value.text).toBe("中?");
  expect(send(tool(false, "complete"))).toBe(true);
  expect(send(append("command", 8n, "late"))).toBe(false);
  expect(liveText(items.items()[0].kind.value)).toBe(undefined);
  expect(command.kind.case === "toolResult" && command.kind.value.output).toBe("Hi🌱!");
  stop();
});
