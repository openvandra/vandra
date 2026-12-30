import {
  type Agent,
  AgentState,
  type HourUsage,
  type ModelUsage,
  type Provider,
  ProviderKind,
  type ProviderLimits,
} from "@vandra/app";
import { accountLimits, type PlanLimits } from "../shared/planLimits.ts";
import { agentNames, providerAddress, usersOf } from "../shared/providers.ts";
export type Spent = {
  requests: number;
  input: number;
  cacheRead: number;
  cacheWrite: number;
  output: number;
  cost: number;
  unpriced: number;
};
const empty = (): Spent => ({
  requests: 0,
  input: 0,
  cacheRead: 0,
  cacheWrite: 0,
  output: 0,
  cost: 0,
  unpriced: 0,
});
function add(sum: Spent, usage: ModelUsage): void {
  sum.requests += Number(usage.requests);
  sum.input += Number(usage.tokens?.input ?? 0n);
  sum.cacheRead += Number(usage.tokens?.cacheRead ?? 0n);
  sum.cacheWrite += Number(usage.tokens?.cacheWrite ?? 0n);
  sum.output += Number(usage.tokens?.output ?? 0n);
  sum.cost += usage.cost;
  sum.unpriced += Number(usage.unpriced);
}
export const tokens = (spent: Spent) =>
  spent.input + spent.cacheRead + spent.cacheWrite + spent.output;
export function dayOf(ms: number): number {
  const date = new Date(ms);
  date.setHours(0, 0, 0, 0);
  return date.getTime();
}
export function daysBack(now: number, days: number): number {
  const date = new Date(dayOf(now));
  date.setDate(date.getDate() - days);
  return date.getTime();
}
export function since(hours: HourUsage[], from: number): Spent {
  const sum = empty();
  for (const hour of hours) if (Number(hour.hourMs) >= from && hour.usage) add(sum, hour.usage);
  return sum;
}
export function by(
  hours: HourUsage[],
  from: number,
  key: (hour: HourUsage) => string,
): { key: string; spent: Spent }[] {
  const sums = new Map<string, Spent>();
  for (const hour of hours) {
    if (Number(hour.hourMs) < from || !hour.usage) continue;
    const k = key(hour);
    let sum = sums.get(k);
    if (!sum) {
      sum = empty();
      sums.set(k, sum);
    }
    add(sum, hour.usage);
  }
  return [...sums]
    .map(([k, spent]) => ({ key: k, spent }))
    .sort((a, b) => b.spent.cost - a.spent.cost || tokens(b.spent) - tokens(a.spent));
}
export const byProject = (hours: HourUsage[], from: number, loose: Set<string>) =>
  by(hours, from, (hour) => (loose.has(hour.cwd) ? "" : hour.checkout || hour.cwd));
export function byDay(hours: HourUsage[], now: number, n: number): { day: number; spent: Spent }[] {
  const sums = new Map(
    by(hours, daysBack(now, n - 1), (hour) => String(dayOf(Number(hour.hourMs)))).map((row) => [
      Number(row.key),
      row.spent,
    ]),
  );
  return Array.from({ length: n }, (_, i) => {
    const day = daysBack(now, n - 1 - i);
    return { day, spent: sums.get(day) ?? empty() };
  });
}
export function names(dirs: string[]): Map<string, string> {
  const paths = new Map(dirs.map((dir) => [dir, dir.split(/[\\/]/).filter(Boolean)]));
  const result = new Map<string, string>();
  for (const [dir, parts] of paths) {
    let n = 1;
    const tail = (path: string[]) => path.slice(-n).join("/");
    while (
      n < parts.length &&
      [...paths].some(([other, path]) => other !== dir && tail(path) === tail(parts))
    )
      n++;
    result.set(dir, tail(parts) || dir);
  }
  return result;
}
const dollars = new Intl.NumberFormat("en", { style: "currency", currency: "USD" });
export const money = (value: number) =>
  value > 0 && value < 0.01 ? `<${dollars.format(0.01)}` : dollars.format(value);

export function axisCeiling(value: number): number {
  if (value <= 0) return 1;
  const power = 10 ** Math.floor(Math.log10(value));
  return ([1, 2, 5, 10].find((multiple) => multiple * power >= value) ?? 10) * power;
}

export function axisMoney(top: number): (value: number) => string {
  const half = top / 2;
  let digits = 0;
  while (digits < 8 && Math.abs(Math.round(half * 10 ** digits) - half * 10 ** digits) > 1e-6)
    digits++;
  if (digits > 0) digits = Math.max(digits, 2);
  const format = new Intl.NumberFormat("en", {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  });
  return (value) => format.format(value);
}

export type UsageInput = {
  key: string;
  name: string;
  hours?: HourUsage[];
  loose: Set<string>;
};

export type UsageSummary = {
  hasHours: boolean;
  sourceCount: number;
  totalCount: number;
  today: Spent;
  week: Spent;
  prevWeekCost: number;
  month: Spent;
  days: { day: number; cost: number; isToday: boolean }[];
  chartTop: number;
  models: { key: string; spent: Spent }[];
  projects: {
    key: string;
    label: string;
    sourceName: string;
    hasProject: boolean;
    spent: Spent;
  }[];
  nodes: { key: string; label: string; spent: Spent }[];
};

const dayMs = 86_400_000;

/**
 * Aggregates every period, daily bar, model, project, and node in a single pass
 * over the sources, using precomputed local-midnight boundaries (zero per-row Date allocations).
 */
export function summarizeUsage(sources: readonly UsageInput[], now: number): UsageSummary {
  const todayMs = dayOf(now);
  const weekFrom = daysBack(now, 6);
  const twoWeekFrom = daysBack(now, 13);
  const monthFrom = daysBack(now, 29);
  // 31 local-midnight bounds cover the 30 days [dayBounds[0], dayBounds[30]).
  const dayBounds = Array.from({ length: 31 }, (_, i) => daysBack(now, 29 - i));
  const tomorrowMs = dayBounds[30]!;
  const dayCosts = new Array<number>(30).fill(0);

  let hasHours = false;
  let totalCount = 0;
  const today = empty();
  const week = empty();
  let prevWeekCost = 0;
  const month = empty();
  const modelSums = new Map<string, Spent>();
  const projects: UsageSummary["projects"] = [];
  const nodes: UsageSummary["nodes"] = [];

  for (const source of sources) {
    const list = source.hours;
    if (list === undefined) continue;
    hasHours = true;
    totalCount += list.length;
    const nodeSpent = empty();
    const projectSums = new Map<string, Spent>();
    for (let i = 0; i < list.length; i++) {
      const hour = list[i]!;
      const usage = hour.usage;
      if (!usage) continue;
      const ms = Number(hour.hourMs);
      if (ms < monthFrom) continue;
      add(month, usage);
      add(nodeSpent, usage);
      if (ms >= twoWeekFrom) {
        if (ms >= weekFrom) {
          add(week, usage);
          if (ms >= todayMs) add(today, usage);
        } else {
          prevWeekCost += usage.cost;
        }
      }
      if (ms < tomorrowMs) {
        let idx = ((ms - monthFrom) / dayMs) | 0;
        if (idx < 0) idx = 0;
        else if (idx > 29) idx = 29;
        while (idx < 29 && ms >= dayBounds[idx + 1]!) idx++;
        while (idx > 0 && ms < dayBounds[idx]!) idx--;
        dayCosts[idx]! += usage.cost;
      }
      const modelKey = usage.model ?? "";
      let modelSum = modelSums.get(modelKey);
      if (!modelSum) {
        modelSum = empty();
        modelSums.set(modelKey, modelSum);
      }
      add(modelSum, usage);
      const projectKey = source.loose.has(hour.cwd) ? "" : hour.checkout || hour.cwd;
      let projectSum = projectSums.get(projectKey);
      if (!projectSum) {
        projectSum = empty();
        projectSums.set(projectKey, projectSum);
      }
      add(projectSum, usage);
    }
    if (nodeSpent.requests > 0) {
      nodes.push({ key: source.key, label: source.name, spent: nodeSpent });
    }
    const labels = names([...projectSums.keys()].filter(Boolean));
    for (const [projectKey, spent] of projectSums) {
      projects.push({
        key: `${source.key}:${projectKey}`,
        label: labels.get(projectKey) ?? "",
        sourceName: source.name,
        hasProject: labels.has(projectKey),
        spent,
      });
    }
  }

  let maxDayCost = 0;
  const days = new Array<{ day: number; cost: number; isToday: boolean }>(30);
  for (let i = 0; i < 30; i++) {
    const cost = dayCosts[i]!;
    if (cost > maxDayCost) maxDayCost = cost;
    const day = dayBounds[i]!;
    days[i] = { day, cost, isToday: day === todayMs };
  }

  const byCost = (a: { spent: Spent }, b: { spent: Spent }) =>
    b.spent.cost - a.spent.cost || tokens(b.spent) - tokens(a.spent);
  const models = [...modelSums].map(([key, spent]) => ({ key, spent })).sort(byCost);
  projects.sort(byCost);
  nodes.sort((a, b) => b.spent.cost - a.spent.cost);

  return {
    hasHours,
    sourceCount: sources.length,
    totalCount,
    today,
    week,
    prevWeekCost,
    month,
    days,
    chartTop: axisCeiling(maxDayCost),
    models,
    projects,
    nodes,
  };
}

export type QuotaRow = {
  id: string;
  name: string;
  agent: string;
  agentName: string;
  localOnly: boolean;
  reach: string;
  signedOut: boolean;
  address: string;
  limits?: ProviderLimits;
};

export function quotaRows(input: {
  agents?: readonly Agent[];
  providers?: readonly Provider[];
  limits?: PlanLimits;
  nodeName?: string;
  onlyOnLabel: string;
  everywhereLabel: string;
  localOnlyLabel: string;
  signedOutLabel: string;
}): QuotaRow[] {
  const agents = [...(input.agents ?? [])];
  const accounts = (input.providers ?? [])
    .filter(
      (provider) =>
        provider.kind === ProviderKind.AGENT_ACCOUNT || provider.kind === ProviderKind.ACCOUNT,
    )
    .toSorted((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
  return accounts.map((provider) => {
    const localOnly = provider.kind === ProviderKind.AGENT_ACCOUNT || provider.local;
    const reach = localOnly
      ? input.nodeName
        ? input.onlyOnLabel.replace("{node}", input.nodeName)
        : input.localOnlyLabel
      : input.everywhereLabel;
    const signedOut =
      provider.kind === ProviderKind.AGENT_ACCOUNT && provider.state === AgentState.SIGNED_OUT;
    const owners = agentNames(usersOf(provider, agents)) || provider.agent;
    return {
      id: provider.id,
      name: provider.name || provider.id,
      agent: provider.agent,
      agentName: owners,
      localOnly,
      reach,
      signedOut,
      address: signedOut ? input.signedOutLabel : providerAddress(provider),
      limits: input.limits ? accountLimits(input.limits, provider) : undefined,
    };
  });
}
