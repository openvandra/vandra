import { create } from "@bufbuild/protobuf";
import { ItemSchema, RequestSchema, ToolKind } from "@vandra/app";
import { expect, test } from "nsh/test";
import { toolPart, turnStatus, turns } from "./turns.ts";

test("tool outcomes come from matching results, including rejection; pending calls never become done", () => {
  const call = create(ItemSchema, {
    id: "call",
    kind: { case: "toolCall", value: { callId: "one", input: '{"command":"synthetic"}' } },
  });
  const unrelated = create(ItemSchema, { kind: { case: "toolResult", value: { callId: "two" } } });
  expect(toolPart(call, [unrelated], []).status).toBe("running");
  const request = create(RequestSchema, { call: "one" });
  expect(toolPart(call, [], [request]).status).toBe("waiting");
  const denied = create(ItemSchema, {
    kind: {
      case: "toolResult",
      value: { callId: "one", error: true, output: "Denied", outputTruncated: true },
    },
  });
  const part = toolPart(call, [denied], []);
  expect(part.status).toBe("error");
  expect(part.output).toBe("Denied");
  expect(part.outputTruncated).toBe("end");
});

test("grouping keeps stable turn identities as streaming parts arrive", () => {
  const user = create(ItemSchema, { id: "user", kind: { case: "user", value: { text: "hello" } } });
  const reasoning = create(ItemSchema, {
    id: "thought",
    kind: { case: "reasoning", value: { text: "thinking" } },
  });
  const response = create(ItemSchema, {
    id: "reply",
    kind: { case: "agent", value: { text: "done" } },
  });
  expect(turns([user, reasoning, response]).map((r) => r.id)).toEqual(["user", "thought"]);
  expect(turns([user, reasoning])[1].id).toBe(turns([user, reasoning, response])[1].id);
});

test("compaction remains visible between adjacent agent turns", () => {
  const before = create(ItemSchema, {
    id: "before",
    kind: { case: "agent", value: { text: "Before" } },
  });
  const compact = create(ItemSchema, {
    id: "compact",
    kind: { case: "compaction", value: { summary: "Summary" } },
  });
  const after = create(ItemSchema, {
    id: "after",
    kind: { case: "agent", value: { text: "After" } },
  });
  expect(turns([before, compact, after]).map((row) => row.id)).toEqual([
    "before",
    "compact",
    "after",
  ]);
});

test("only a recorded interruption marks a turn stopped", () => {
  const call = create(ItemSchema, {
    id: "call",
    kind: { case: "toolCall", value: { callId: "call" } },
  });
  const row = turns([call])[0]!;
  expect(turnStatus(row, false)).toBe("done");
  const interruption = create(ItemSchema, {
    id: "stop",
    kind: { case: "interruption", value: {} },
  });
  expect(turnStatus(turns([call, interruption])[0]!, false)).toBe("stopped");
});

test("what a tool printed so far is shown while it runs, and gives way to what came of it", () => {
  const call = create(ItemSchema, {
    id: "call",
    kind: { case: "toolCall", value: { callId: "one", input: "{}" } },
  });
  const result = (output: string, running: boolean) =>
    create(ItemSchema, {
      kind: { case: "toolResult", value: { callId: "one", output, running } },
    });
  const first = result("one", true);
  const second = result("one two", true);
  const part = toolPart(call, [first, second], []);
  expect(part.status).toBe("running");
  expect(part.output).toBe("one two");
  for (const items of [
    [second, result("all", false)],
    [result("all", false), second],
  ]) {
    const done = toolPart(call, items, []);
    expect(done.status).toBe("done");
    expect(done.output).toBe("all");
  }
});

test("tool titles name the action target even when input is missing or truncated", () => {
  const part = (kind: ToolKind, title: string, input = "{", inputTruncated = false) =>
    toolPart(
      create(ItemSchema, {
        id: "call",
        kind: { case: "toolCall", value: { kind, title, tool: "shell", input, inputTruncated } },
      }),
      [],
      [],
    );
  const script = "make clean\nmake build";
  const input = '{"command":"make check"}';
  for (const command of [
    part(ToolKind.EXECUTE, script, input),
    part(ToolKind.EXECUTE, script, "{", true),
  ]) {
    expect(command.description).toBeUndefined();
    expect(command.command).toBe(script);
  }
  expect(part(ToolKind.EXECUTE, "", input).command).toBe("make check");
  expect(part(ToolKind.EXECUTE, "", input, true).command).toBeUndefined();
  expect(part(ToolKind.EXECUTE, "", "{").command).toBeUndefined();
  expect(part(ToolKind.READ, "src/app.ts").path).toBe("src/app.ts");
  expect(part(ToolKind.EDIT, "src/test.ts").path).toBe("src/test.ts");
  expect(part(ToolKind.SEARCH, "config").pattern).toBe("config");
  expect(part(ToolKind.UNSPECIFIED, "Other").description).toBe("Other");
});

test("pictures read later stay with the prompt that mentioned them", () => {
  const user = (id: string, text: string, attachedTo = "") =>
    create(ItemSchema, {
      id,
      kind: { case: "user", value: { text, attachedTo, images: attachedTo ? [{ blob: id }] : [] } },
    });
  const first = user("first", "Look @a @b");
  const items = [first, user("a", "@a", "first"), user("b", "@b", "a"), user("other", "Look")];
  const rows = turns(items);
  expect(rows.map((row) => row.id)).toEqual(["first", "other"]);
  expect(rows[0].user?.kind.value).toMatchObject({
    text: "Look",
    images: [{ blob: "a" }, { blob: "b" }],
  });
  expect(first.kind.value).toMatchObject({ text: "Look @a @b", images: [] });
  expect(turns(items.slice(1)).map((row) => row.id)).toEqual(["a", "other"]);
});
