import { type Agent, PermissionRisk } from "@vandra/app";

// DefaultPermissionPreference is the device-wide default permission tier for
// manually started conversations, mapped uniformly across every agent.
export type DefaultPermissionPreference =
  | "last-used"
  | "read-only"
  | "ask"
  | "auto-edit"
  | "full"
  | "dangerous";

export type ResolvedUnifiedPermission =
  | { kind: "inherit" }
  | { kind: "matched"; id: string }
  | { kind: "unsupported" };

const validPreferences: ReadonlySet<string> = new Set<DefaultPermissionPreference>([
  "last-used",
  "read-only",
  "ask",
  "auto-edit",
  "full",
  "dangerous",
]);

export function isDefaultPermissionPreference(
  value: unknown,
): value is DefaultPermissionPreference {
  return typeof value === "string" && validPreferences.has(value);
}

const riskRank: Readonly<Record<Exclude<PermissionRisk, PermissionRisk.UNSPECIFIED>, number>> = {
  [PermissionRisk.READ_ONLY]: 1,
  [PermissionRisk.ASK]: 2,
  [PermissionRisk.AUTO_EDIT]: 3,
  [PermissionRisk.FULL]: 4,
};

const targetRiskOf: Readonly<
  Record<
    Exclude<DefaultPermissionPreference, "last-used" | "dangerous">,
    Exclude<PermissionRisk, PermissionRisk.UNSPECIFIED>
  >
> = {
  "read-only": PermissionRisk.READ_ONLY,
  ask: PermissionRisk.ASK,
  "auto-edit": PermissionRisk.AUTO_EDIT,
  full: PermissionRisk.FULL,
};

// resolveUnifiedPermission maps a device-wide permission tier onto one of
// agent's declared permission IDs without depending on agent-specific IDs.
// Levels with UNSPECIFIED risk are never assumed safe. Except when preference
// is "dangerous", resolution never silently escalates to a riskier tier (or to
// "dangerous"): if an agent has no known-risk non-dangerous level at or below
// the requested tier, it returns { kind: "unsupported" } so callers block
// creation until the user explicitly chooses a permission for the draft.
export function resolveUnifiedPermission(
  agent: Pick<Agent, "permissions"> & { terminal?: boolean },
  preference: DefaultPermissionPreference | undefined,
): ResolvedUnifiedPermission {
  if (!preference || preference === "last-used" || agent.terminal) {
    return { kind: "inherit" };
  }
  if (agent.permissions.length === 0) {
    return { kind: "unsupported" };
  }
  if (preference === "dangerous") {
    const exact = agent.permissions.find((level) => level.id === "dangerous");
    if (exact) return { kind: "matched", id: exact.id };
    const known = agent.permissions.filter((level) => level.risk !== PermissionRisk.UNSPECIFIED);
    if (known.length === 0) return { kind: "unsupported" };
    let best = known[0]!;
    for (const level of known) {
      if (
        riskRank[level.risk as Exclude<PermissionRisk, PermissionRisk.UNSPECIFIED>] >=
        riskRank[best.risk as Exclude<PermissionRisk, PermissionRisk.UNSPECIFIED>]
      ) {
        best = level;
      }
    }
    return { kind: "matched", id: best.id };
  }

  const candidates = agent.permissions.filter(
    (level) => level.id !== "dangerous" && level.risk !== PermissionRisk.UNSPECIFIED,
  );
  if (candidates.length === 0) return { kind: "unsupported" };

  const targetRank = riskRank[targetRiskOf[preference]];
  // Prefer the last matching level in the target tier (e.g. AGY "auto" over "accept-edits"),
  // or step down to the highest known-risk level strictly safer than requested.
  let exact: (typeof candidates)[number] | undefined;
  let safer: (typeof candidates)[number] | undefined;
  for (const level of candidates) {
    const rank = riskRank[level.risk as Exclude<PermissionRisk, PermissionRisk.UNSPECIFIED>];
    if (rank === targetRank) {
      exact = level;
    } else if (
      rank < targetRank &&
      (!safer ||
        rank >= riskRank[safer.risk as Exclude<PermissionRisk, PermissionRisk.UNSPECIFIED>])
    ) {
      safer = level;
    }
  }
  const chosen = exact ?? safer;
  return chosen ? { kind: "matched", id: chosen.id } : { kind: "unsupported" };
}

// draftPermissionIssue reports when a draft cannot safely apply the configured
// device-wide default permission: "unsupported" means the agent offers levels
// that the user must explicitly choose from; "unavailable" means the agent
// declares no permission levels at all and cannot enforce the chosen tier.
export function draftPermissionIssue(
  agent: (Pick<Agent, "permissions"> & { terminal?: boolean }) | undefined,
  permission: string | undefined,
  preference: DefaultPermissionPreference | undefined,
): "unsupported" | "unavailable" | undefined {
  if (!agent) return undefined;
  if (permission) {
    if (agent.permissions.some((level) => level.id === permission)) return undefined;
    return agent.permissions.length === 0 ? "unavailable" : "unsupported";
  }
  if (resolveUnifiedPermission(agent, preference).kind !== "unsupported") {
    return undefined;
  }
  return agent.permissions.length === 0 ? "unavailable" : "unsupported";
}
