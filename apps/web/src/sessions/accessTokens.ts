import { create } from "@bufbuild/protobuf";
import { MAX_TOKEN_DAYS, type TokenScope, TokenScopeSchema } from "@vandra/app";

export type ScopeKind = "network" | "node" | "project" | "session";
export const scopeKinds: ScopeKind[] = ["network", "node", "project", "session"];

// tokenScope is the scope a person chose: kind, and for a project its
// directory or for a session its id; null when what it needs is missing.
export function tokenScope(kind: ScopeKind, target: string): TokenScope | null {
  const v = target.trim();
  switch (kind) {
    case "network":
      return create(TokenScopeSchema, { kind: { case: "network", value: {} } });
    case "node":
      return create(TokenScopeSchema, { kind: { case: "node", value: {} } });
    case "project":
      return v.startsWith("/") || /^[A-Za-z]:\\/.test(v)
        ? create(TokenScopeSchema, { kind: { case: "project", value: v } })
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

// scopeOf is a kept token's scope as a kind and what it names.
export function scopeOf(scope: TokenScope | undefined): { kind: ScopeKind; target: string } {
  switch (scope?.kind.case) {
    case "project":
      return { kind: "project", target: scope.kind.value };
    case "session":
      return { kind: "session", target: scope.kind.value };
    case "node":
      return { kind: "node", target: "" };
    default:
      return { kind: "network", target: "" };
  }
}
