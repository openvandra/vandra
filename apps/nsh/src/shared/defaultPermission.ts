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

const riskRank: Readonly<Record<PermissionRisk, number>> = {
  [PermissionRisk.UNSPECIFIED]: 0,
  [PermissionRisk.READ_ONLY]: 1,
  [PermissionRisk.ASK]: 2,
  [PermissionRisk.AUTO_EDIT]: 3,
  [PermissionRisk.FULL]: 4,
};

const targetRiskOf: Readonly<
  Record<Exclude<DefaultPermissionPreference, "last-used" | "dangerous">, PermissionRisk>
> = {
  "read-only": PermissionRisk.READ_ONLY,
  ask: PermissionRisk.ASK,
  "auto-edit": PermissionRisk.AUTO_EDIT,
  full: PermissionRisk.FULL,
};

// resolveUnifiedPermission maps a device-wide permission tier onto one of
// agent's declared permission IDs without depending on agent-specific IDs.
// Except when preference is "dangerous", it never silently escalates to a
// riskier tier than requested (or to "dangerous") if an agent lacks an exact
// match; it steps down to the nearest safer non-dangerous level, or the
// agent's safest non-dangerous level when none is safer.
export function resolveUnifiedPermission(
  agent: Pick<Agent, "permissions">,
  preference: DefaultPermissionPreference | undefined,
): string | undefined {
  if (!preference || preference === "last-used" || agent.permissions.length === 0) {
    return undefined;
  }
  if (preference === "dangerous") {
    const exact = agent.permissions.find((level) => level.id === "dangerous");
    if (exact) return exact.id;
    let best = agent.permissions[0]!;
    for (const level of agent.permissions) {
      if (riskRank[level.risk] >= riskRank[best.risk]) best = level;
    }
    return best.id;
  }

  const candidates = agent.permissions.filter((level) => level.id !== "dangerous");
  if (candidates.length === 0) return undefined;

  const targetRank = riskRank[targetRiskOf[preference]];
  // Prefer the last matching level in the target tier (e.g. AGY "auto" over "accept-edits").
  let exact: (typeof candidates)[number] | undefined;
  let safer: (typeof candidates)[number] | undefined;
  let safest = candidates[0]!;
  for (const level of candidates) {
    const rank = riskRank[level.risk];
    if (rank === targetRank) {
      exact = level;
    } else if (rank < targetRank && (!safer || rank >= riskRank[safer.risk])) {
      safer = level;
    }
    if (rank < riskRank[safest.risk]) {
      safest = level;
    }
  }
  return (exact ?? safer ?? safest).id;
}
