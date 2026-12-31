import { decodeId, parseLink, parseTwin } from "@vandra/app";
import { signal } from "nsh";
import { relayLink } from "../shared/relays.ts";
import type { Snapshot } from "./client.ts";
import { pairingTarget } from "./invite.ts";
import { hex } from "./outbox.ts";

export type SessionDestination = {
  network: string;
  node: string;
  session: string;
  nodeIsKey?: boolean;
};
export type NativeLink =
  | { kind: "app" }
  | { kind: "relay"; relay: string }
  | { kind: "session"; target: SessionDestination }
  | { kind: "invite"; text: string; target?: SessionDestination };
export const pendingInvite = () =>
  signal<Extract<NativeLink, { kind: "invite" | "relay" }> | undefined>(undefined);
export function readNativeLink(text: string): NativeLink {
  if (new TextEncoder().encode(text).length > 4096) throw new Error("This link is too long.");
  const value = text.trim().replace(/^vandra:/i, "vandra:");
  const link = value.startsWith("vandra:") ? parseLink(value) : parseTwin(value).link;
  if (link.kind === "app") return { kind: "app" };
  if (link.kind === "relay") {
    const relay = relayLink(link.relay);
    if (!relay) throw new Error("Invalid relay link.");
    return { kind: "relay", relay };
  }
  if (link.kind === "invite") {
    pairingTarget(value, "ios");
    return {
      kind: "invite",
      text: value,
      target: link.invite.open
        ? {
            network: hex(decodeId(link.invite.network)),
            node: hex(decodeId(link.invite.key)),
            session: link.invite.open,
            nodeIsKey: true,
          }
        : undefined,
    };
  }
  if (link.kind !== "session" || !("uri" in link) || !link.uri.session)
    throw new Error("This kind of link is not supported by the native client yet.");
  return {
    kind: "session",
    target: {
      network: hex(decodeId(link.uri.network)),
      node: hex(decodeId(link.uri.node)),
      session: link.uri.session,
    },
  };
}
// Transcript input can name a conversation, never an invitation, app action
// or HTTPS twin. In particular, an invite's optional open field is not a link.
export function replySession(url: string): SessionDestination | undefined {
  if (!url.startsWith("vandra://networks/") || url.includes("#") || url.length > 1024)
    return undefined;
  try {
    const link = readNativeLink(url);
    return link.kind === "session" ? link.target : undefined;
  } catch {
    return undefined;
  }
}

type ReplyCatalog = Pick<
  Snapshot,
  "networkId" | "nodeResourceId" | "nodeId" | "sidebarNodes" | "sessions"
>;

export function replyNode(target: SessionDestination, state: ReplyCatalog) {
  if (target.network !== state.networkId || target.nodeIsKey) return undefined;
  return target.node === state.nodeResourceId
    ? state.nodeId
    : state.sidebarNodes.find((node) => node.resource === target.node)?.key;
}

export function replyRow(target: SessionDestination, state: ReplyCatalog) {
  const key = replyNode(target, state);
  if (!key) return undefined;
  const sessions =
    key === state.nodeId
      ? state.sessions
      : state.sidebarNodes.find((node) => node.key === key)?.sessions;
  return sessions?.find((session) => session.id === target.session);
}

// Read the latest local mirror again at press time. Unlike a launch URL a
// reply must not leave a pending destination behind during a reconnect.
export function replyNodeKey(
  target: SessionDestination,
  state: ReplyCatalog & Pick<Snapshot, "phase" | "connected" | "topology">,
) {
  if (target.network !== state.networkId)
    throw new Error("This conversation belongs to another Network. Switch Networks first.");
  const key = replyNode(target, state);
  if (!key) throw new Error("The linked Node is not available in this Network.");
  const online =
    key === state.nodeId
      ? state.connected
      : state.topology.some((node) => node.id === key && node.connection === "connected");
  if (state.phase !== "paired" || !online)
    throw new Error("The linked Node is not connected. Try again when it is online.");
  if (!replyRow(target, state))
    throw new Error("The linked conversation is not available on this Node.");
  return key;
}

export function linkedSession(
  target: SessionDestination,
  state: Pick<
    Snapshot,
    "phase" | "connected" | "networkId" | "nodeId" | "nodeResourceId" | "sessionsReady" | "sessions"
  >,
): string | undefined {
  if (state.phase !== "paired") return undefined;
  if (target.network !== state.networkId)
    throw new Error("This conversation belongs to another Network. Switch Networks first.");
  if (!(target.nodeIsKey ? state.nodeId : state.nodeResourceId)) return undefined;
  if (target.node !== (target.nodeIsKey ? state.nodeId : state.nodeResourceId))
    throw new Error("This conversation belongs to another Node. Select that Node first.");
  if (!state.connected || !state.sessionsReady) return undefined;
  if (!state.sessions.some((session) => session.id === target.session))
    throw new Error("The linked conversation is not available on this Node.");
  return target.session;
}
