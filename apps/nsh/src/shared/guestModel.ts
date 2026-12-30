import { create, fromBinary } from "@bufbuild/protobuf";
import { TokenKind, verifyToken } from "@openvandra/keywire";
import type { Remote } from "@openvandra/keywire/state";
import {
  AppCommands,
  DOMAIN,
  decodeShareLink,
  type Grant,
  GrantSchema,
  type Guest,
  type Reach,
  type Request,
  SessionSchema,
  SessionState,
  type SharedSession,
  ShareLevel,
} from "@vandra/app";

export const sameKey = (a: Uint8Array, b: Uint8Array) =>
  a.length === b.length && a.every((v, i) => v === b[i]);
export const shareId = (id: Uint8Array) =>
  Array.from(id, (b) => b.toString(16).padStart(2, "0")).join("");

export function verifiedInvite(value: string, now = Date.now()) {
  const link = decodeShareLink(value);
  const token = verifyToken(link.invite, link.reach!.network, now, DOMAIN);
  if (token.kind !== TokenKind.INVITE || !sameKey(link.reach!.nodeKey, token.nodeKey))
    throw new Error("Invalid invite");
  const grant = fromBinary(GrantSchema, token.grant);
  if (
    !grant.scope?.kind.case ||
    grant.level < ShareLevel.VIEW ||
    grant.level > ShareLevel.MANAGE ||
    !grant.session ||
    (grant.expiresMs !== 0n && grant.expiresMs <= BigInt(now))
  )
    throw new Error("Invalid invite");
  if (grant.level >= ShareLevel.MESSAGE && grant.scope.kind.case !== "whole")
    throw new Error("Invalid invite");
  if (
    grant.level >= ShareLevel.APPROVE &&
    (grant.expiresMs === 0n || grant.expiresMs > BigInt(now + 7 * 86400_000))
  )
    throw new Error("Invalid invite");
  return { link, token, grant, id: shareId(token.shareId) };
}

// Each enum has an explicit entry: an unknown level grants nothing.
export function guestActions(level: ShareLevel) {
  const valid = level >= ShareLevel.VIEW && level <= ShareLevel.MANAGE;
  return {
    view: valid,
    send: valid && level >= ShareLevel.MESSAGE,
    queue: valid && level >= ShareLevel.MESSAGE,
    editQueue:
      valid && level >= ShareLevel.MESSAGE
        ? level === ShareLevel.MANAGE
          ? ("all" as const)
          : ("own" as const)
        : false,
    stop:
      valid && level >= ShareLevel.MESSAGE
        ? level >= ShareLevel.APPROVE
          ? ("all" as const)
          : ("own" as const)
        : false,
    answer:
      valid && level >= ShareLevel.MESSAGE
        ? level >= ShareLevel.APPROVE
          ? ("all" as const)
          : ("ownQuestions" as const)
        : false,
    manage: valid && level === ShareLevel.MANAGE,
  };
}

export const ownsGuest = (
  guest: Guest | undefined,
  id: Uint8Array,
  network: Uint8Array | undefined,
  device: Uint8Array,
) =>
  !!guest &&
  sameKey(guest.share, id) &&
  (network
    ? !guest.anonymous && sameKey(guest.network, network)
    : guest.anonymous && guest.network.length === 0) &&
  sameKey(guest.device, device);
export function canAnswerGuest(level: ShareLevel, request: Request, own: boolean) {
  const actions = guestActions(level);
  return (
    !request.answer &&
    // Starting a session, and giving a secret, are the owner's alone.
    request.kind.case !== "start" &&
    request.kind.case !== "secret" &&
    (actions.answer === "all" ||
      (actions.answer === "ownQuestions" && own && request.kind.case === "questions"))
  );
}
export const canStopGuest = (level: ShareLevel, own: boolean) =>
  guestActions(level).stop === "all" || (guestActions(level).stop === "own" && own);

const allowedCommands = new Set([
  "session.send",
  "queue.remove",
  "queue.edit",
  "turn.cancel",
  "request.answer",
  "session.update",
  "session.compact",
  "session.archive",
  "session.archiveLeaf",
]);
const manageCommands = new Set([
  "session.update",
  "session.compact",
  "session.archive",
  "session.archiveLeaf",
]);

export function guestCommands(client: Remote, id: Uint8Array, level: ShareLevel) {
  return new AppCommands({
    command: (name, payload = new Uint8Array()) => {
      if (
        !allowedCommands.has(name) ||
        !guestActions(level).send ||
        (manageCommands.has(name) && !guestActions(level).manage)
      )
        return Promise.resolve({ accepted: false, code: "forbidden", message: "" });
      return client.command(name, payload);
    },
    writeBlob: (_, data) =>
      guestActions(level).send
        ? client.writeBlob(`share/${shareId(id)}/upload`, data)
        : Promise.reject(new Error("Forbidden guest upload")),
  });
}

export function guestQueries(
  client: Remote,
  _id: Uint8Array,
  level: ShareLevel,
): Pick<Remote, "query"> {
  return {
    query: (name, payload) => {
      if (!guestActions(level).manage || (name !== "file.find" && name !== "git.changes"))
        return Promise.reject(new Error("Forbidden guest query"));
      return client.query(name, payload);
    },
  };
}

export function guestSession(view: SharedSession, grant: Grant) {
  return create(SessionSchema, {
    ...create(SessionSchema, view.session),
    id: view.session?.id || grant.session,
    title: view.title,
    state: view.session?.state ?? (view.running ? SessionState.RUNNING : SessionState.IDLE),
  });
}

export type GuestPath = { kind: "direct" | "relay"; url: string };
export function guestPaths(reach: Reach): GuestPath[] {
  const usable = (urls: string[]) =>
    [...new Set(urls)]
      .filter((value) => {
        try {
          const url = new URL(value);
          return (
            !url.username && !url.password && (url.protocol === "wss:" || url.protocol === "ws:")
          );
        } catch {
          return false;
        }
      })
      .slice(0, 32);
  return [
    ...usable(reach.endpoints).map((url) => ({ kind: "direct" as const, url })),
    ...usable(reach.relays).map((url) => ({ kind: "relay" as const, url })),
  ];
}
