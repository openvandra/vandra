import type { MessageParty } from "./messageEnvelope.ts";

// What each of the Node's tools shows as; message_send asking a reply is
// an ask.
const nodeTools = {
  session_list: "sessions",
  message_send: "send",
  message_wait: "wait",
  session_create: "start",
  turn_cancel: "stop",
  session_archive: "archive",
  session_update: "update",
  session_watch: "watch",
  session_unwatch: "unwatch",
  session_watches: "watches",
} as const;
type NodeTool = (typeof nodeTools)[keyof typeof nodeTools] | "ask";
export type MessageStatus =
  | "delivered"
  | "replied"
  | "working"
  | "queued"
  | "refused"
  | "failed"
  | "unreachable";
export interface MessageResult {
  message: string;
  target?: MessageParty;
  status: MessageStatus;
  reply: string;
  reason: string;
}
export interface NodeToolView {
  tool: NodeTool;
  target?: MessageParty;
  text: string;
  status?: MessageStatus | "stopped" | "archived";
  reply: string;
  watchNames?: string[];
  watchOutput?: string;
  reason: string;
  results: MessageResult[];
  sessions: MessageParty[];
}

const object = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);
const string = (v: unknown): string => (typeof v === "string" ? v : "");
const optionalStrings = (v: Record<string, unknown>, keys: string[]) =>
  keys.every((k) => v[k] === undefined || typeof v[k] === "string");
function party(v: unknown): MessageParty | undefined {
  if (!object(v) || !string(v.uri) || !optionalStrings(v, ["title", "project", "agent", "node"]))
    return;
  return {
    uri: string(v.uri),
    title: string(v.title),
    project: string(v.project),
    agent: string(v.agent),
    node: string(v.node),
  };
}
// messageId is the id a message's uri ends in.
const messageId = (uri: string) => uri.slice(uri.lastIndexOf("/") + 1);

// sent is a message as a tool said it stood, or as the Node says it stands
// now, where asks has it.
function sent(v: unknown, asks: ReadonlyMap<string, MessageStatus>): MessageResult | undefined {
  if (
    !object(v) ||
    !["delivered", "replied", "working", "queued", "refused", "failed", "unreachable"].includes(
      string(v.status),
    ) ||
    !optionalStrings(v, ["reply", "error"])
  )
    return;
  const target = party(v.target);
  if (v.target !== undefined && !target) return;
  return {
    message: string(v.message),
    ...(target ? { target } : {}),
    status: asks.get(messageId(string(v.message))) ?? (v.status as MessageStatus),
    reply: string(v.reply),
    reason: string(v.error),
  };
}

// Unknown or cut JSON stays in the ordinary tool viewer; never guess an
// outcome. An ask stands as asks, how the Node says the asks the session
// sent stand now, has it; else as the tool said.
export function nodeToolView(
  name: string | undefined,
  input: string,
  output?: string,
  error = false,
  asks: ReadonlyMap<string, MessageStatus> = new Map(),
): NodeToolView | undefined {
  if (!name || !Object.hasOwn(nodeTools, name)) return;
  let args: unknown;
  try {
    args = JSON.parse(input);
  } catch {
    return;
  }
  if (!object(args)) return;
  const shown = nodeTools[name as keyof typeof nodeTools];
  const tool: NodeTool = shown === "send" && args.reply === true ? "ask" : shown;
  const uri = string(
    tool === "stop" || tool === "archive" || tool === "update" ? args.session : args.to,
  );
  const view: NodeToolView = {
    tool,
    text: string(
      tool === "start" ? args.prompt : tool === "ask" || tool === "send" ? args.text : "",
    ),
    reply: "",
    reason: "",
    results: [],
    sessions: [],
    ...(uri ? { target: { uri } } : {}),
  };
  if (output === undefined) return view;
  if (error || output.startsWith("error: ")) {
    view.reason = output.replace(/^error: /, "");
    view.status = /^(?:refused\b)/.test(view.reason) ? "refused" : "failed";
    return view;
  }
  let result: unknown;
  try {
    result = JSON.parse(output);
  } catch {
    return;
  }
  if (tool === "watch") {
    if (!object(result) || result.status !== "watching" || !object(result.watch)) return;
    return {
      ...view,
      watchNames: [string(result.watch.name)],
      watchOutput: string(result.first_output),
    };
  }
  if (tool === "unwatch") {
    if (!object(result) || result.status !== "cancelled") return;
    return view;
  }
  if (tool === "watches") {
    if (!object(result) || !Array.isArray(result.watches) || !result.watches.every(object)) return;
    return { ...view, watchNames: result.watches.map((watch) => string(watch.name)) };
  }
  if (tool === "sessions") {
    if (!Array.isArray(result)) return;
    const sessions = result.map(party);
    if (sessions.some((p) => !p)) return;
    return { ...view, sessions: sessions as MessageParty[] };
  }
  if (tool === "update") {
    if (!object(result) || !string(result.session) || !optionalStrings(result, ["title"])) return;
    return { ...view, target: { uri: string(result.session), title: string(result.title) } };
  }
  if (tool === "stop") {
    if (!object(result) || !["idle", "working"].includes(string(result.previous_status))) return;
    return { ...view, status: "stopped" };
  }
  if (tool === "archive") {
    if (!object(result) || result.status !== "archived") return;
    return { ...view, status: "archived" };
  }
  if (tool === "wait") {
    if (!Array.isArray(result)) return;
    const results = result.map((r) => sent(r, asks));
    if (results.some((r) => !r)) return;
    view.results = results as MessageResult[];
    if (view.results.length === 1) Object.assign(view, view.results[0]);
    else {
      const status = [
        "failed",
        "refused",
        "unreachable",
        "queued",
        "working",
        "replied",
        "delivered",
      ].find((s) => view.results.some((r) => r.status === s)) as MessageStatus | undefined;
      if (status) view.status = status;
    }
    return view;
  }
  const message = sent(result, asks);
  if (!message) return;
  Object.assign(view, message);
  if (tool === "start") {
    if (!object(result) || !string(result.session)) return;
    view.target = { ...view.target, uri: string(result.session) };
  }
  return view;
}
