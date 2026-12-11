import { create } from "@bufbuild/protobuf";
import {
  MAX_TOKEN_DAYS,
  type Token,
  type TokenScope,
  TokenScopeSchema,
  uriNodeId,
} from "@vandra/app";

export type ScopeKind = "network" | "node" | "project" | "session";
export const scopeKinds: ScopeKind[] = ["network", "node", "project", "session"];

// tokenScope is the scope a person chose: kind, and for a project its
// directory or for a session its id or URI; null when what it needs is
// missing. A scope of a Node, a project or a session is made at that Node,
// which names itself in it.
export function tokenScope(kind: ScopeKind, target: string): TokenScope | null {
  const v = target.trim();
  switch (kind) {
    case "network":
      return create(TokenScopeSchema, { kind: { case: "network", value: {} } });
    case "node":
      return create(TokenScopeSchema, { kind: { case: "node", value: {} } });
    case "project":
      return v.startsWith("/") || /^[A-Za-z]:\\/.test(v)
        ? create(TokenScopeSchema, { kind: { case: "project", value: { dir: v } } })
        : null;
    case "session":
      return v ? create(TokenScopeSchema, { kind: { case: "session", value: v } }) : null;
  }
}

// tokenExpiry is when a token made now for days ends, or null unless days
// is a whole 1 to MAX_TOKEN_DAYS: a token always ends.
export function tokenExpiry(days: string, now = Date.now()): bigint | null {
  const n = Number(days);
  if (!days.trim() || !Number.isInteger(n) || n < 1 || n > MAX_TOKEN_DAYS) return null;
  return BigInt(now + n * 86_400_000);
}

// scopeOf is a kept token's scope as a kind, what it names, and the id of
// the Node it names, if it names one.
export function scopeOf(scope: TokenScope | undefined): {
  kind: ScopeKind;
  target: string;
  node: string;
} {
  switch (scope?.kind.case) {
    case "project":
      return { kind: "project", target: scope.kind.value.dir, node: scope.kind.value.node };
    case "session":
      return { kind: "session", target: scope.kind.value, node: "" };
    case "node":
      return { kind: "node", target: "", node: scope.kind.value.node };
    default:
      return { kind: "network", target: "", node: "" };
  }
}

// mergeTokens is the Network's tokens from what each Node holds: each
// once, with its latest use at any Node, the newest first.
export function mergeTokens(held: readonly (readonly Token[])[]): Token[] {
  const byId = new Map<string, Token>();
  for (const tokens of held)
    for (const t of tokens) {
      const seen = byId.get(t.id);
      if (!seen || t.lastUsedMs > seen.lastUsedMs) byId.set(t.id, t);
    }
  return [...byId.values()].sort((a, b) => Number(b.createdMs - a.createdMs));
}

// nodeName is the name of the Node whose URI id is id, among nodes, whose
// node is their roster id in hex.
export function nodeName(nodes: readonly { node?: string; name: string }[], id: string): string {
  if (!id) return "";
  return nodes.find((n) => n.node && uriNodeId(n.node) === id)?.name ?? id;
}
