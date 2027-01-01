import {
  type AgentAccount,
  LimitKind,
  LimitStatus,
  type LimitWindow,
  limitsId,
  type Provider,
  ProviderKind,
  type ProviderLimits,
} from "@vandra/app";
import { formatPercent } from "./format.ts";
import { getMessageLocale, t } from "./messages.ts";

export type PlanLimits = ReadonlyMap<string, ProviderLimits>;
export const noPlanLimits: PlanLimits = new Map();

// networkLimits is a machine's plan observations with the Network's other
// machines': an account is one plan wherever it runs, so each of its
// windows is as the latest of them saw it. The agents' own sign-ins are
// each machine's, and only its own.
export function networkLimits(own: PlanLimits, others: readonly PlanLimits[]): PlanLimits {
  if (others.length === 0) return own;
  const out = new Map(own);
  for (const limits of others) {
    for (const [id, row] of limits) {
      if (id.startsWith("home:")) continue;
      const windows = new Map((out.get(id)?.windows ?? []).map((w) => [w.id, w]));
      for (const w of row.windows) {
        const had = windows.get(w.id);
        if (!had || w.observedAtMs > had.observedAtMs) windows.set(w.id, w);
      }
      out.set(id, { ...row, provider: id, windows: [...windows.values()] });
    }
  }
  return out;
}

const isAccountKind = (kind: ProviderKind | undefined) =>
  kind === ProviderKind.ACCOUNT || kind === ProviderKind.AGENT_ACCOUNT;

// An endpoint (or a provider no longer in the catalog) has no plan allowance.
export function planLimitsKey(
  choice: { provider: string; agent: string },
  providers: Provider[],
): string | undefined {
  if (choice.provider && !isAccountKind(providers.find((p) => p.id === choice.provider)?.kind))
    return undefined;
  return limitsId(choice.provider, choice.agent);
}

export function limitsFor(
  limits: PlanLimits,
  choice: { provider: string; agent: string },
  providers: Provider[],
): ProviderLimits | undefined {
  const key = planLimitsKey(choice, providers);
  return key === undefined ? undefined : limits.get(key);
}

// accountWindow is what to show of choice's plan beside it: its tightest
// window, null for an account of which nothing usable is known, nothing
// for a choice without a plan of its own. It is the account's alone:
// never another account's, nor the agent's own sign-in's.
export function accountWindow(
  limits: PlanLimits,
  choice: { provider: string; agent: string; account?: AgentAccount | undefined },
  providers: Provider[],
  now: number = Date.now(),
): LimitWindow | null | undefined {
  const window = tightestWindow(limitsFor(limits, choice, providers), now);
  if (window) return window;
  // An own sign-in is not necessarily a subscription. Only show a missing
  // reading for agents that report plans, and never for a key-based login.
  if (!choice.provider && !["claude", "codex", "agy", "agy-acp"].includes(choice.agent))
    return undefined;
  const account = choice.provider
    ? providers.find((p) => p.id === choice.provider)?.account
    : choice.account;
  if (/API key|Amazon Bedrock|Google Vertex AI/i.test(account?.label ?? "")) return undefined;
  return planLimitsKey(choice, providers) !== undefined ? null : undefined;
}

// accountLimits is what was seen of an account provider's plan.
export function accountLimits(limits: PlanLimits, p: Provider): ProviderLimits | undefined {
  return isAccountKind(p.kind) ? limits.get(limitsId(p.id, "")) : undefined;
}

// windowReached says a window is used up: the agent said so, or its use
// is at or over all of it.
export function windowReached(window: LimitWindow): boolean {
  return window.status === LimitStatus.REACHED || (window.usedFraction ?? 0) >= 1;
}

// windowPassed says a window has reset since it was seen: what was used
// in it no longer holds, and nothing is known of it until it is seen again.
export function windowPassed(window: LimitWindow, now: number): boolean {
  return window.resetsAtMs !== 0n && Number(window.resetsAtMs) <= now;
}

// Exhaustion is useful even when the agent did not report a percentage.
export function displayableWindow(window: LimitWindow, now: number): boolean {
  return !windowPassed(window, now) && (window.usedFraction !== undefined || windowReached(window));
}

export interface WindowGroup {
  group: string;
  windows: LimitWindow[];
}

// windowGroups clusters a plan's windows by group in the order they appear,
// placing ungrouped windows first.
export function windowGroups(windows: readonly LimitWindow[]): WindowGroup[] {
  const groups = new Map<string, LimitWindow[]>();
  for (const window of windows) {
    const list = groups.get(window.group);
    if (list) list.push(window);
    else groups.set(window.group, [window]);
  }
  return [...groups.entries()]
    .sort(([a], [b]) => Number(a !== "") - Number(b !== ""))
    .map(([group, list]) => ({ group, windows: list }));
}

// partitionGroupWindows separates unmetered exhausted windows from metered
// windows inside a single group so exhausted alerts stay under their group heading.
export function partitionGroupWindows(
  windows: readonly LimitWindow[],
  now: number,
): { exhausted: LimitWindow[]; metered: LimitWindow[] } {
  const exhausted: LimitWindow[] = [];
  const metered: LimitWindow[] = [];
  for (const window of windows) {
    if (window.usedFraction === undefined && windowReached(window) && !windowPassed(window, now))
      exhausted.push(window);
    else metered.push(window);
  }
  return { exhausted, metered };
}

// A window used up takes priority, its share known or not; within either
// set, highest usage wins. A window that has reset since it was seen says
// nothing.
export function tightestWindow(
  row: ProviderLimits | undefined,
  now: number = Date.now(),
): LimitWindow | undefined {
  let best: LimitWindow | undefined;
  for (const window of row?.windows ?? []) {
    if (!displayableWindow(window, now)) continue;
    const reached = windowReached(window);
    const bestReached = best !== undefined && windowReached(best);
    if (
      !best ||
      (reached && !bestReached) ||
      (reached === bestReached && (window.usedFraction ?? 1) > (best.usedFraction ?? 1))
    )
      best = window;
  }
  return best;
}

// windowName is a window's short name beside its share: "5h", "Week",
// else its agent's label.
export function windowName(window: LimitWindow): string {
  switch (window.kind) {
    case LimitKind.FIVE_HOUR:
      return t("limits.fiveHour");
    case LimitKind.WEEK:
      return t("limits.week");
    default:
      return window.label || window.id;
  }
}

// limitSummary is a plan's tightest window in a few words: "5h 95%", or,
// used up, "5h full · back 00:00".
export function limitSummary(window: LimitWindow, now: number): string {
  const name = windowName(window);
  if (windowReached(window))
    return window.resetsAtMs === 0n
      ? t("limits.full", { window: name })
      : t("limits.fullUntil", { window: name, time: limitReset(window.resetsAtMs, now) });
  return `${name} ${window.usedFraction === undefined ? t("limits.unknown") : limitPercent(window.usedFraction)}`;
}

export const limitPercent = formatPercent;

export function limitFreshness(observedMs: bigint, now: number): string {
  if (observedMs === 0n) return t("limits.unknown");
  const minutes = Math.floor(Math.max(0, now - Number(observedMs)) / 60_000);
  if (minutes === 0) return t("limits.now");
  if (minutes < 60) return t("limits.minutesAgo", { n: minutes });
  if (minutes < 24 * 60) return t("limits.hoursAgo", { n: Math.floor(minutes / 60) });
  return t("limits.daysAgo", { n: Math.floor(minutes / (24 * 60)) });
}

// Observations older than this are shown with their age.
export const staleAfterMs = 15 * 60_000;

// limitResetIn says how long until a window resets, in its two largest
// units, "—" once it is due: a passed reset says nothing about the window
// until it is observed again.
export function limitResetIn(ms: bigint, now: number): string {
  const minutes = Math.ceil((Number(ms) - now) / 60_000);
  if (ms === 0n || minutes <= 0) return t("limits.unknown");
  const unit = (key: "limits.minutes" | "limits.hours" | "limits.days", n: number) => t(key, { n });
  if (minutes < 60) return unit("limits.minutes", minutes);
  const [major, minor] =
    minutes < 24 * 60
      ? [
          unit("limits.hours", Math.floor(minutes / 60)),
          minutes % 60 && unit("limits.minutes", minutes % 60),
        ]
      : [
          unit("limits.days", Math.floor(minutes / (24 * 60))),
          Math.floor(minutes / 60) % 24 && unit("limits.hours", Math.floor(minutes / 60) % 24),
        ];
  return minor ? `${major} ${minor}` : major;
}

// limitReset is when a window resets, in the browser's zone: the time
// alone on the day it is seen, with the day otherwise.
export function limitReset(ms: bigint, now: number, locale: string = getMessageLocale()): string {
  if (ms === 0n) return t("limits.unknown");
  const sameDay = new Date(Number(ms)).toDateString() === new Date(now).toDateString();
  return new Intl.DateTimeFormat(locale, {
    ...(sameDay ? {} : { month: "numeric", day: "numeric", weekday: "short" }),
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(Number(ms));
}

// limitResetCountdown words the remaining time until a reset in the active
// language ("in 2h 30m", "2 小时 30 分钟后"), undefined once due or unknown.
export function limitResetCountdown(ms: bigint, now: number): string | undefined {
  if (ms === 0n || Number(ms) <= now) return undefined;
  return t("limits.in", { duration: limitResetIn(ms, now) });
}

// limitResetDetail describes when a window resets, pairing a localized
// countdown with its local clock time while active, or undefined when the
// reset time is unknown.
export function limitResetDetail(
  window: LimitWindow,
  now: number,
  compact: boolean,
  locale: string = getMessageLocale(),
): string | undefined {
  if (window.resetsAtMs === 0n) return undefined;
  const at = limitReset(window.resetsAtMs, now, locale);
  const countdown = limitResetCountdown(window.resetsAtMs, now);
  if (compact) return countdown ? `${countdown} · ${at}` : at;
  const resets = t("limits.resets", { time: at });
  return countdown ? `${countdown} · ${resets}` : resets;
}
