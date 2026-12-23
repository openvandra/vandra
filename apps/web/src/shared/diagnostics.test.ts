import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  EventSchema,
  RequestKind,
  RequestOutcome,
  SessionSchema,
  TurnEnd,
  TurnSchema,
  TurnStatus,
} from "@vandra/app";
import { expect, it } from "vitest";
import { diagnostics, pageDiagnostics } from "./diagnostics.ts";
import { importRecovery } from "./importRecovery.ts";
import { reportError } from "./shell.ts";

it("keeps the redacted render failure when import recovery starts but cannot navigate", async () => {
  let attempts = 0;
  const recover = importRecovery({ getItem: () => null, setItem: () => {} }, async () => {
    attempts++;
    return false;
  });
  reportError(
    new TypeError("Failed to fetch dynamically imported module: https://example.invalid/hidden.js"),
    "render",
    "",
    recover,
  );
  await Promise.resolve();
  expect(attempts).toBe(1);
  const report = pageDiagnostics.report("Linux");
  expect(report).toContain("UI render TypeError");
  expect(report).not.toContain("example.invalid");
  expect(report).not.toContain("hidden.js");
});

it("reports the web release when there is no shell version", () => {
  const now = () => 5000;
  const log = diagnostics(now, "1.2.3");
  expect(log.report("Linux")).toContain("OS=Linux version=1.2.3");
  expect(log.report("Android", "1.2.4")).toContain("OS=Android version=1.2.4");
  for (const version of ["", "1.2.3-private", "1.2.3?token=private"]) {
    const report = diagnostics(now, version).report("Linux");
    expect(report).toContain("OS=Linux version=unknown");
    expect(report).not.toContain("private");
  }
});

it("allows bounded clock skew for live Node events and recently completed turns", () => {
  const log = diagnostics(() => 600000);
  log.nodeEvent(
    "a",
    create(EventSchema, {
      session: "a",
      atMs: 650000n,
      payload: { case: "requestOpened", value: { kind: RequestKind.SECRET } },
    }),
  );
  log.conversation(
    create(SessionSchema),
    [create(TurnSchema, { endedMs: 650000n, outcome: { status: TurnStatus.FAILED } })],
    undefined,
    0,
    false,
    { nodeOS: undefined, nodeVersion: undefined, agentVersion: undefined, behind: false },
  );
  const report = log.report("Linux");
  expect(report).toContain("Node request opened SECRET");
  expect(report).toContain("Node turn FAILED");
});

it("keeps error location and turn status without carrying arbitrary strings into the report", () => {
  const log = diagnostics(() => 5000);
  const unsafe =
    "private@example.test /home/private/project Bearer private sk-private ?token=private http://private.local";
  const error = new TypeError(unsafe);
  error.stack = `${error}\n    at private (https://private.local/private.js:12:45)`;
  log.error(error, "runtime");
  log.conversation(
    create(SessionSchema, {
      id: unsafe,
      agent: "pi",
      provider: unsafe,
      permission: unsafe,
      model: unsafe,
      title: unsafe,
    }),
    [
      create(TurnSchema, {
        id: unsafe,
        endedMs: 4000n,
        outcome: { status: TurnStatus.FAILED, error: unsafe, code: unsafe },
      }),
    ],
    undefined,
    1,
    false,
    {
      nodeOS: unsafe,
      nodeVersion: `1.2.3-${unsafe}`,
      agentVersion: unsafe,
      behind: false,
      requestKind: unsafe,
    },
  );
  const report = log.report(`Linux ${unsafe}`, unsafe);
  expect(report).not.toContain("private");
  expect(report).toContain("TypeError at <script>:12:45");
  expect(report).toContain("Node turn FAILED");
  expect(report).toContain("agent=pi");
  expect(report).toContain("permission=<custom>");
  expect(report).toContain("redaction v4");
});

it("keeps stack locations separate from messages and identifies the failure source", () => {
  const log = diagnostics(() => 5000);
  const message = "private.js:1234567:7654321\n    at secret (private.js:11111:22222)";
  log.error(message, "runtime");
  log.error(Object.create(null), "rejection");
  const error = new TypeError(message);
  error.stack = `${error}\nfn@https://private.test/app.js:42:7`;
  log.error(error, "render", "\n    at Component (private.tsx:81:9)");
  const report = log.report("Linux");
  expect(report).not.toMatch(/private|1234567|7654321|11111|22222/);
  expect(report).toContain("UI runtime Error");
  expect(report).toContain("UI rejection Error");
  expect(report).toContain("UI render TypeError at <script>:42:7 at <script>:81:9");
});

it("bounds event count, frame count and age even for a burst of failures", () => {
  let at = 0;
  const log = diagnostics(() => at);
  const error = new SyntaxError("failed");
  error.stack = "at fn (app.js:1:2)\n".repeat(100);
  for (let i = 0; i < 50; i++) log.error(error, "runtime");
  const report = log.report("Android", "0.2.83");
  expect(report.match(/SyntaxError/g)).toHaveLength(32);
  expect(report.length).toBeLessThan(8192);
  at += 300001;
  expect(log.report("Android")).not.toContain("SyntaxError");
});

it("keeps known Node failures and versions while dropping oldest complete lines to fit the byte budget", () => {
  const log = diagnostics(() => 5000);
  const turn = create(TurnSchema, {
    endedMs: 5000n,
    compaction: true,
    outcome: { status: TurnStatus.FAILED, code: "model_unavailable" },
  });
  const session = create(SessionSchema, {
    id: "q".repeat(26),
    agent: "codex",
    permission: "workspace",
    lastTurn: turn.outcome!,
  });
  const environment = {
    nodeKey: "a".repeat(64),
    nodeOS: "linux",
    nodeVersion: "v0.2.83",
    agentVersion: "0.123.0",
    behind: true,
  };
  log.conversation(session, [turn], undefined, 0, false, environment);
  const first = log.report("Linux");
  expect(first).toContain("permission=workspace ");
  expect(first).toContain("Node compaction FAILED code=model_unavailable");
  expect(first).toContain("behind=true nodeOS=linux nodeVersion=v0.2.83 agentVersion=0.123.0");
  // Include session labels so the byte budget binds before the entry limit.
  for (let i = 1; i <= 32; i++) log.conversation(session, [], undefined, i, false, environment);
  log.error("RangeError: failure", "runtime");
  const report = log.report("Linux");
  expect(new TextEncoder().encode(report).length).toBeLessThanOrEqual(8192);
  expect(report).toContain("requests=32 ");
  expect(report).not.toContain("requests=2 ");
  expect(report).toContain("lastTurn=FAILED code=model_unavailable");
  expect(report).toMatch(/UI runtime RangeError$/);
});

it("distinguishes Claude full access from automatic Node approval", () => {
  const log = diagnostics(() => 5000);
  for (const permission of ["bypassPermissions", "dangerous"]) {
    const session = create(SessionSchema, { agent: "claude", permission });
    log.conversation(session, [], undefined, 0, false, {
      nodeOS: undefined,
      nodeVersion: undefined,
      agentVersion: undefined,
      behind: false,
    });
  }
  const report = log.report("Linux");
  expect(report).toContain("permission=bypassPermissions ");
  expect(report).toContain("permission=dangerous ");
});

it("keeps only the viewed session's structured Node events at their original times", () => {
  const log = diagnostics(() => 600000);
  const secret = "private@example.test /home/private Bearer private ?token=private";
  const event = { session: secret, type: secret, project: secret, cwd: secret, atMs: 410000n };
  const receive = (payload: NonNullable<MessageInitShape<typeof EventSchema>["payload"]>) =>
    log.nodeEvent(secret, create(EventSchema, { ...event, payload }));
  receive({
    case: "requestOpened",
    value: { kind: RequestKind.PERMISSION, request: secret, title: secret },
  });
  receive({ case: "requestClosed", value: { outcome: RequestOutcome.WITHDRAWN, request: secret } });
  receive({ case: "sessionStatus", value: { changed: [secret], quiet: true, retry: true } });
  receive({ case: "sessionCompacted", value: { turn: secret, reattached: true } });
  receive({
    case: "turnEnded",
    value: {
      turn: secret,
      error: secret,
      code: secret,
      outcome: TurnEnd.FAILED,
      retryAtMs: 700000n,
    },
  });
  const report = log.report("Linux");
  expect(report).toContain("1970-01-01T00:06:50.000Z Node request opened PERMISSION");
  expect(report).toContain("Node request closed WITHDRAWN");
  expect(report).toContain("quiet=true retry=true");
  expect(report).toContain("Node compacted reattached=true");
  expect(report).toContain("Node turn ended FAILED retryScheduled=true");
  expect(report).not.toContain("private");
});

it("ignores unviewed, expired, future and unrelated events before they can evict recent errors", () => {
  const log = diagnostics(() => 600000);
  log.error("RangeError: failed", "runtime");
  const before = log.report("Linux");
  const event = create(EventSchema, {
    session: "a",
    atMs: 500000n,
    payload: { case: "requestOpened", value: { kind: RequestKind.SECRET } },
  });
  for (let i = 0; i < 40; i++) {
    log.nodeEvent(undefined, event);
    log.nodeEvent("b", event);
    log.nodeEvent("a", { ...event, atMs: 299999n });
    log.nodeEvent("a", { ...event, atMs: 660001n });
    log.nodeEvent(
      "a",
      create(EventSchema, {
        session: "a",
        atMs: 500000n,
        payload: { case: "watchAttention", value: { attention: "private" } },
      }),
    );
  }
  expect(log.report("Linux")).toBe(before);
  // A reconnect may replay a full page of older, but still recent, events.
  for (let i = 0; i < 40; i++) log.nodeEvent("a", event);
  const replay = log.report("Linux");
  expect(replay.match(/Node request opened SECRET/g)).toHaveLength(31);
  expect(replay).toMatch(/UI runtime RangeError$/);
});

it("keeps the last observed view in a burst without extending its lifetime", () => {
  let at = 1000;
  const log = diagnostics(() => at);
  const session = create(SessionSchema, { agent: "pi", model: "qwen4-max" });
  log.conversation(session, [], undefined, 1, false, {
    nodeOS: "linux",
    nodeVersion: "0.2.83",
    agentVersion: undefined,
    requestKind: "permission",
    behind: true,
  });
  at += 2000;
  for (let i = 0; i < 40; i++) log.error("TypeError: Failed to fetch", "runtime");
  const report = log.report("Linux");
  expect(report).toContain("model=qwen4-max");
  expect(report).toContain("pending=permission");
  expect(report.match(/UI runtime TypeError: Failed to fetch/g)).toHaveLength(31);
  at = 301001;
  expect(log.report("Linux")).not.toContain("pending=permission");
  expect(log.report("Linux")).toContain("UI runtime TypeError");
});

it("reports fixed failure messages without the source URL, property or process output", () => {
  const log = diagnostics(() => 5000);
  const secret = "https://private.test/session?token=private";
  log.error(`TypeError: Failed to fetch dynamically imported module: ${secret}`, "runtime");
  log.error(`TypeError: Cannot read properties of undefined (reading '${secret}')`, "runtime");
  for (const error of ["pi: nothing to compact yet", `pi ended: ${secret}`]) {
    log.nodeEvent(
      "a",
      create(EventSchema, {
        session: "a",
        atMs: 5000n,
        payload: { case: "turnEnded", value: { outcome: TurnEnd.FAILED, error } },
      }),
    );
  }
  const report = log.report("Linux");
  expect(report).toContain("TypeError: Failed to fetch dynamically imported module");
  expect(report).toContain("TypeError: Cannot read properties of undefined");
  expect(report).toContain("pi: nothing to compact yet");
  expect(report).not.toContain("pi ended");
  expect(report).not.toContain("private");
});

it("keeps a crash when a busy session continues to publish events after it", () => {
  let at = 5000;
  const log = diagnostics(() => at);
  log.error("RangeError: Maximum call stack size exceeded", "render", "\n    at fn (app.js:12:9)");
  const event = create(EventSchema, {
    session: "a",
    payload: { case: "sessionStatus", value: { running: true } },
  });
  for (let i = 0; i < 40; i++) log.nodeEvent("a", { ...event, atMs: BigInt(++at) });
  const report = log.report("Linux");
  expect(report).toContain("RangeError: Maximum call stack size exceeded at <script>:12:9");
  expect(report.match(/Node status/g)).toHaveLength(31);
  expect(report.indexOf("RangeError")).toBeLessThan(report.indexOf("Node status"));
  at = 305001;
  expect(log.report("Linux")).not.toContain("RangeError");
});

it("links the open request to the view and its answer without identifying the device", () => {
  const log = diagnostics(() => 600000);
  const id = "q".repeat(26);
  const nodeKey = "a".repeat(64);
  const request = "b".repeat(32);
  const device = "c".repeat(64);
  const session = create(SessionSchema, { id, agent: "pi" });
  const env = {
    nodeKey,
    nodeOS: "linux",
    nodeVersion: undefined,
    agentVersion: undefined,
    behind: false,
    requestKind: "permission",
    requestId: request,
  };
  log.conversation(session, [], undefined, 1, false, env);
  const event = {
    session: id,
    atMs: 500000n,
    actor: { who: { case: "device" as const, value: device } },
  };
  log.nodeEvent(
    id,
    create(EventSchema, {
      ...event,
      seq: 4n,
      payload: { case: "requestOpened", value: { request, kind: RequestKind.PERMISSION } },
    }),
    nodeKey,
  );
  log.nodeEvent(
    id,
    create(EventSchema, {
      ...event,
      seq: 5n,
      payload: { case: "requestClosed", value: { request, outcome: RequestOutcome.ANSWERED } },
    }),
    nodeKey,
  );
  const report = log.report("Linux");
  expect(report.match(/session=<session-1>/g)).toHaveLength(3);
  expect(report.match(/request=<request-1>/g)).toHaveLength(3);
  expect(report.match(/actor=<device-1>/g)).toHaveLength(2);
  for (const value of [id, nodeKey, request, device]) expect(report).not.toContain(value);

  log.conversation(session, [], undefined, 1, false, { ...env, nodeKey: "d".repeat(64) });
  const other = log.report("Linux");
  expect(other).toContain("session=<session-2>");
  expect(other).toContain("request=<request-2>");
});

it("counts a feed entry once without losing the same sequence on a different Node", () => {
  const log = diagnostics(() => 600000);
  const session = "m".repeat(26);
  const event = create(EventSchema, {
    session,
    seq: 12n,
    atMs: 500000n,
    actor: { who: { case: "token", value: "e".repeat(64) } },
    payload: { case: "sessionStatus", value: { running: true } },
  });
  for (let i = 0; i < 40; i++) log.nodeEvent(session, event, "a".repeat(64));
  log.nodeEvent(session, event, "b".repeat(64));
  const report = log.report("Linux");
  expect(report.match(/Node status/g)).toHaveLength(2);
  expect(report).not.toContain("actor=");
  expect(report).not.toContain("e".repeat(64));
});
