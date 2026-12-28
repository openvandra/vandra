import { type Item, type Request, ToolKind } from "@vandra/app";
import { liveText } from "./live-text.ts";

export type TurnRow = { id: string; user?: Item; items: Item[] };
const shownKinds = new Set<string>([
  "user",
  "agent",
  "reasoning",
  "toolCall",
  "toolResult",
  "compaction",
  "plan",
  "usage",
  "interruption",
  "notice",
]);
// opensRow tells whether an item can begin a row, given the messages before it.
export function opensRow(item: Item, users: ReadonlySet<string>) {
  if (item.kind.case === "user" && users.has(item.kind.value.attachedTo)) return false;
  return shownKinds.has(item.kind.case ?? "");
}
// starts holds the first items of turns the agent began on its own, with no message.
export function turns(items: readonly Item[], starts?: ReadonlySet<string>): TurnRow[] {
  const rows: TurnRow[] = [];
  const users = new Map<string, TurnRow>();
  let current: TurnRow | undefined;
  for (const item of items) {
    if (!shownKinds.has(item.kind.case ?? "")) continue;
    if (item.kind.case === "compaction") {
      rows.push({ id: item.id, items: [item] });
      current = undefined;
    } else if (item.kind.case === "user") {
      const part = item.kind.value;
      const target = part.attachedTo ? users.get(part.attachedTo) : undefined;
      if (target?.user?.kind.case === "user") {
        // Some agents read @mentions later. Keep the untouched transcript for editing.
        const user = target.user.kind.value;
        const at = user.text.indexOf(part.text);
        const text =
          part.text && at >= 0 && !/\S/.test(user.text[at + part.text.length] ?? " ")
            ? `${user.text.slice(0, at).trimEnd()} ${user.text.slice(at + part.text.length).trimStart()}`.trim()
            : user.text;
        target.user = {
          ...target.user,
          kind: {
            case: "user",
            value: {
              ...user,
              text,
              images: [...user.images, ...part.images],
            },
          },
        };
        users.set(item.id, target);
        continue;
      }
      const row = { id: item.id, user: item, items: [] };
      users.set(item.id, row);
      rows.push(row);
      current = undefined;
    } else {
      if (!current || starts?.has(item.id)) {
        current = { id: item.id, items: [] };
        rows.push(current);
      }
      current.items.push(item);
    }
  }
  return rows;
}

export function turnStatus(row: TurnRow, running: boolean): "running" | "stopped" | "done" {
  return running
    ? "running"
    : row.items.some((item) => item.kind.case === "interruption")
      ? "stopped"
      : "done";
}

export type TranscriptIndex = {
  results: Map<string, Extract<Item["kind"], { case: "toolResult" }>["value"]>;
  calls: Set<string>;
  waiting: Set<string>;
};

export function indexTranscript(
  items: readonly Item[],
  requests: readonly Request[],
): TranscriptIndex {
  const results: TranscriptIndex["results"] = new Map();
  const calls = new Set<string>();
  const waiting = new Set<string>();
  for (const item of items) {
    if (item.kind.case === "toolCall") calls.add(item.kind.value.callId);
    else if (item.kind.case === "toolResult") {
      // What a tool printed so far gives way to what came of it.
      const held = results.get(item.kind.value.callId);
      if (!held || held.running) results.set(item.kind.value.callId, item.kind.value);
    }
  }
  for (const request of requests) if (!request.answer) waiting.add(request.call);
  return { results, calls, waiting };
}

export function toolPart(item: Item, items: readonly Item[], requests: readonly Request[]) {
  return indexedToolPart(item, indexTranscript(items, requests));
}

export function indexedToolPart(item: Item, index: TranscriptIndex) {
  if (item.kind.case !== "toolCall") throw new Error("Expected a tool call");
  const call = item.kind.value;
  const output = index.results.get(call.callId);
  const waiting = index.waiting.has(call.callId);
  const kind = (
    {
      [ToolKind.READ]: "read",
      [ToolKind.EDIT]: "edit",
      [ToolKind.SEARCH]: "search",
      [ToolKind.EXECUTE]: "command",
    } as Record<number, string>
  )[call.kind];
  const input: Record<string, unknown> = kind && !call.title ? toolInput(item, call) : {};
  const field = (key: string) => (typeof input[key] === "string" ? input[key] : undefined);
  // A built-in tool's title is its target. In particular a shell title
  // can be an entire script, not a human description of what it does.
  return {
    type: "tool" as const,
    id: item.id,
    kind,
    status:
      output && !output.running
        ? output.error
          ? ("error" as const)
          : ("done" as const)
        : waiting
          ? ("waiting" as const)
          : ("running" as const),
    description: kind ? undefined : call.title || call.tool,
    command: kind === "command" ? call.title || field("command") : undefined,
    path:
      kind === "read" || kind === "edit"
        ? call.title || field("path") || field("file_path")
        : undefined,
    pattern: kind === "search" ? call.title || field("pattern") : undefined,
    output: liveText(output) ? undefined : output?.output,
    outputTruncated:
      output?.outputTruncated || output?.outputHeadCut ? ("end" as const) : undefined,
  };
}

const parsed = new WeakMap<Item, Record<string, unknown>>();

function toolInput(item: Item, call: { inputTruncated: boolean; input: string }) {
  const cached = parsed.get(item);
  if (cached) return cached;
  let input: Record<string, unknown> = {};
  if (!call.inputTruncated) {
    const raw = call.input;
    // Large payloads are available in full in the paged details viewer.
    if (raw.length <= 32768) {
      try {
        const value = JSON.parse(raw);
        if (value && typeof value === "object" && !Array.isArray(value)) input = value;
      } catch {}
    }
  }
  parsed.set(item, input);
  return input;
}
