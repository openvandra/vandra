import { ToolKind } from "@vandra/app";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { AgentToolCall } from "@/components/agent-turn";
import type { Entry } from "./model.ts";
import { nodeToolView } from "./nodeTool.ts";
import { noAsks, parts } from "./TurnView.tsx";

const target = {
  uri: "synthetic-session",
  title: "Review the change",
  agent: "codex",
  node: "remote-test",
};
const result = {
  message: "synthetic-message",
  target,
  status: "replied",
  reply: "A **good** change.",
  error: "",
};
// The Node's name for each tool as shown; an ask is a send asking a reply.
const named = (tool: string) =>
  ({
    sessions: "session_list",
    send: "message_send",
    ask: "message_send",
    wait: "message_wait",
    start: "session_create",
    stop: "turn_cancel",
    update: "session_update",
  })[tool] ?? tool;
function call(
  shown: string,
  output: string | undefined = JSON.stringify(result),
): Entry & { kind: "tool" } {
  return {
    kind: "tool",
    id: "tool",
    callId: "call",
    tool: "shell",
    toolKind: ToolKind.EXECUTE,
    nodeTool: named(shown),
    title: "script",
    input: JSON.stringify({
      to: target.uri,
      reply: shown === "ask",
      text: "Please **review**.",
      prompt: "Review this",
      session: target.uri,
    }),
    inputTruncated: false,
    live: output === undefined,
    ended: false,
    durationMs: 72000,
    changes: [],
    result:
      output === undefined ? undefined : { output, error: false, truncated: false, images: [] },
  };
}
function words(e: Entry & { kind: "tool" }, running = false) {
  const step = parts([e], running, false, noAsks)[0] as AgentToolCall;
  expect(step.type).toBe("tool");
  return {
    step,
    html: renderToStaticMarkup(
      <>
        {step.title}
        {step.outcome}
        {step.progress}
        {step.details}
      </>,
    ),
  };
}
it.each([
  ["send", { ...result, status: "delivered" }, "Sent to", "Delivered"],
  ["ask", result, "Asked", "Replied"],
  ["start", { ...result, session: target.uri, status: "working" }, "Started", "Working"],
  ["stop", { previous_status: "working" }, "Stopped", "Stopped"],
  ["sessions", [target], "Listed sessions", "1 session"],
  ["wait", [result], "Waited", "Replied"],
])("maps %s onto one step with its verb, status, and target", (tool, output, verb, status) => {
  const { html, step } = words(call(tool as string, JSON.stringify(output)));
  expect(step.kind).toBe(`node-${tool}`);
  expect(html).toContain(verb);
  expect(html).toContain(status);
  expect(html).toContain(tool === "stop" ? "Untitled conversation" : target.title);
  if (tool === "stop")
    expect(
      nodeToolView(named("stop"), call("stop").input, JSON.stringify(output))?.target?.uri,
    ).toBe(target.uri);
});
it.each(["delivered", "replied", "working", "queued", "refused", "failed", "unreachable"])(
  "uses the %s outcome from the Node",
  (status) => {
    const { html } = words(
      call("ask", JSON.stringify({ ...result, status, error: "Synthetic reason" })),
    );
    expect(html).toContain(status[0]!.toUpperCase() + status.slice(1));
    expect(html).toContain("Synthetic reason");
  },
);
it("previews replies, renders full markdown, and includes the call duration", () => {
  const { step, html } = words(call("ask"));
  expect(step.progress).toBe(result.reply);
  expect(html).toContain("Replied · 1m 12s");
  expect(html).toContain('data-streamdown="strong">good</span>');
  expect(html).toContain('data-streamdown="strong">review</span>');
});
it("keeps an in-flight ask pending without claiming delivery", () => {
  const e = call("ask");
  e.result = undefined;
  const { html } = words(e, true);
  expect(html).toContain("Asking…");
  expect(html).not.toContain("Delivered");
  expect(html).not.toContain("Replied");
});
it("does not infer success from a missing result in an ended call", () => {
  const e = call("ask");
  e.result = undefined;
  e.ended = true;
  const { step } = words(e);
  expect(step.outcome).toBeUndefined();
});
it.each(["error: refused (cycle): Synthetic refusal", "error: Synthetic failure"])(
  "shows plain tool errors (%s)",
  (output) => {
    const { html } = words(call("ask", output));
    expect(html).toContain(output.includes("refused") ? "Refused" : "Failed");
    expect(html).toContain(output.slice(7));
  },
);
it("leaves the mark of a call that failed to the turn", () => {
  const e = call("ask", "error: Synthetic failure");
  e.result!.error = true;
  const { step, html } = words(e);
  expect(step.status).toBe("error");
  expect(html).toContain("Failed");
  expect(html).not.toContain('data-slot="status-mark"');
  expect(words(call("ask")).html).toContain('data-slot="status-mark"');
});
it("keeps each wait result and its failure reason", () => {
  const view = nodeToolView(
    named("wait"),
    "{}",
    JSON.stringify([
      result,
      { ...result, message: "second", status: "failed", error: "Synthetic failure" },
    ]),
  );
  expect(view?.status).toBe("failed");
  expect(view?.results).toHaveLength(2);
  expect(
    words(call("wait", JSON.stringify(view?.results.map((r) => ({ ...r, error: r.reason }))))).html,
  ).toContain("Synthetic failure");
});
it("names the session a change reached, by what the Node says of it", () => {
  const view = nodeToolView(
    "session_update",
    '{"permission":"ask"}',
    JSON.stringify({ session: target.uri, title: target.title, permission: "ask" }),
  );
  expect(view).toMatchObject({ tool: "update", target: { uri: target.uri, title: target.title } });
  expect(nodeToolView("session_update", "{}", '{"title":"x"}')).toBeUndefined();
});
it.each(["sessions", "wait"])("accepts an empty %s result", (tool) => {
  expect(nodeToolView(named(tool), "{}", "[]")).toMatchObject({ tool, results: [], sessions: [] });
});
it.each([
  ["unknown", "{}", "{}"],
  ["ask", "junk", "{}"],
  ["ask", "[]", "{}"],
  ["ask", "{}", "junk"],
  ["ask", "{}", "null"],
  ["ask", "{}", '{"status":"surprise"}'],
  ["ask", "{}", '{"status":"replied","target":42}'],
  ["sessions", "{}", "{}"],
  ["sessions", "{}", "[null]"],
  ["wait", "{}", '[{"status":"unknown"}]'],
  ["stop", "{}", "{}"],
  ["start", "{}", JSON.stringify(result)],
])("falls back for unsupported or malformed data (%s, %s, %s)", (tool, input, output) => {
  expect(nodeToolView(named(tool), input, output)).toBeUndefined();
});
it.each(["input", "output"])("keeps cut %s in the ordinary viewer", (cut) => {
  const e = call("ask");
  if (cut === "input") e.inputTruncated = true;
  else e.result!.truncated = true;
  expect((parts([e], false, false, noAsks)[0] as AgentToolCall).kind).toBe("command");
});
it("never treats a tool name alone as a Node tool", () => {
  const e = call("ask");
  delete e.nodeTool;
  expect((parts([e], false, false, noAsks)[0] as AgentToolCall).kind).toBe("command");
});
it("shows an ask as the Node says it stands now, not as it stood when the call returned", () => {
  const working = { ...result, message: "vandra://x/messages/m1", status: "working", reply: "" };
  const now = new Map([["m1", "replied" as const]]);
  expect(
    nodeToolView(named("ask"), call("ask").input, JSON.stringify(working), false, now)?.status,
  ).toBe("replied");
  expect(nodeToolView(named("ask"), call("ask").input, JSON.stringify(working))?.status).toBe(
    "working",
  );
  const waited = nodeToolView(
    named("wait"),
    "{}",
    JSON.stringify([working, { ...working, message: "vandra://x/messages/m2", status: "queued" }]),
    false,
    new Map([
      ["m1", "replied" as const],
      ["m2", "failed" as const],
    ]),
  );
  expect(waited?.status).toBe("failed");
});

it("shows the complete plain AI card with inert markup", () => {
  const text = "Week\nMon | 18\nWed | -2\n[x](https://example.com) <script>no()</script>";
  const { step } = words(
    call("ui_show", JSON.stringify({ text, a2ui: { version: "1.0", messages: [] } })),
  );
  const html = renderToStaticMarkup(<>{step.media}</>);
  expect(html).toContain("AI card");
  expect(html).toContain("Wed | -2");
  expect(html).not.toContain("href=");
  expect(html).not.toContain("<script>");
  expect(html).not.toContain("messages");
});

import { messageEnvelope } from "./messageEnvelope.ts";
import { retryMessage } from "./retryMessage.ts";
import { UserMessage } from "./UserMessage.tsx";

it("keeps card labels and multiline values in ordinary user bubbles", () => {
  const from = `vandra://networks/${"a".repeat(52)}/nodes/${"a".repeat(26)}/sessions/${"a".repeat(26)}`;
  const envelope = `<vandra-message from="${from}" id="${from}/messages/${"a".repeat(26)}" kind="ask">\nhello\n</vandra-message>`;
  expect(messageEnvelope(envelope)?.kind).toBe("ask");
  for (const value of [
    envelope,
    '<vandra-retry attempt="1" of="3">retry</vandra-retry>',
    "/compact\nmore",
    "Deploy (Release target: Staging, Notify release channel: No)",
    "Continue (Choose a site: East, Note: unchanged)",
    `Deploy (Note: /compact\n${envelope})`,
  ]) {
    const text = `Selected: ${value}`;
    expect(messageEnvelope(text)).toBeUndefined();
    expect(retryMessage(text)).toBeUndefined();
    const html = renderToStaticMarkup(
      <UserMessage entry={{ kind: "message", id: "sample", role: "user", text, live: false }} />,
    );
    expect(html).toContain("Selected:");
    expect(html).not.toContain('role="status"');
    expect(html).not.toContain("<vandra-");
  }
});
it("does not mark an incomplete card as unavailable", () => {
  const e = call("ui_show", "{");
  e.result!.running = true;
  expect(renderToStaticMarkup(words(e, true).step.media)).not.toContain("Card unavailable");
});
