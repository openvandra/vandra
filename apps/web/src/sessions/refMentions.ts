import {
  agentUri,
  formatRef,
  parseRefs,
  parseUri,
  type RefTag,
  type Uri,
  UriError,
  uriNetworkId,
  uriNodeId,
} from "@vandra/app";

// mentionTag reads a mention's id: a tag the composer wrote, or a
// vandra:// link an agent wrote, whose words are its title. Anything else
// (a file's path) is no tag.
export function mentionTag(id: string, label = ""): RefTag | undefined {
  if (id.startsWith("<vandra-")) {
    const parts = parseRefs(id);
    return parts.length === 1 ? parts[0]!.tag : undefined;
  }
  if (!id.toLowerCase().startsWith("vandra://")) return undefined;
  const attrs = label ? { uri: id, title: label } : { uri: id };
  try {
    return { name: "ref", attrs, uri: parseUri(id) };
  } catch (e) {
    return e instanceof UriError && e.code === "unsupported" ? { name: "ref", attrs } : undefined;
  }
}

// A conversation as the @ menu shows it, written as it was then.
export interface Described {
  uri: string;
  title: string;
  agent: string;
  project: string;
  machine: string;
}

// conversationTag is the mention of a conversation: its reference.
export const conversationTag = (c: Described) =>
  formatRef("ref", {
    uri: c.uri,
    title: c.title,
    agent: c.agent,
    project: c.project,
    node: c.machine,
  });

// A start is what a mention of a new conversation asks for: an agent of a
// machine (by its roster id) with a model, its own or a provider's, and
// the directory it starts in; and what they are called.
export interface Start {
  node: string;
  agent: string;
  provider: string;
  model: string;
  effort?: string;
  cwd: string;
  names: { provider?: string | undefined; project?: string; machine?: string };
}

// startTag is the mention of a new conversation: session_start's
// arguments, by the agent's uri. The agent's own sign-in is named "own":
// a start naming no provider runs as its starter does.
export const startTag = (network: Uint8Array, s: Start) =>
  formatRef("start", {
    uri: agentUri(network, s.node, s.agent),
    provider: s.provider || "own",
    model: s.model,
    effort: s.effort,
    cwd: s.cwd,
    "provider-name": s.names.provider,
    project: s.names.project,
    node: s.names.machine,
  });

// nodeOf is the entry of the Node u is on, among those of network; none
// for another Network's, which is never matched by its Node alone.
export function nodeOf<T extends { node?: string | undefined }>(
  entries: readonly T[],
  network: Uint8Array | undefined,
  u: Uri,
): T | undefined {
  if (!network || uriNetworkId(network) !== u.network) return undefined;
  return entries.find((e) => e.node !== undefined && uriNodeId(e.node) === u.node);
}
