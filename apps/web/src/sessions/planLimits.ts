import {
  LimitStatus,
  type LimitWindow,
  limitsId,
  type Provider,
  ProviderKind,
  type ProviderLimits,
} from "@vandra/app";
import { t } from "../shared/messages.ts";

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

// An endpoint (or a provider no longer in the catalog) has no plan allowance.
export function planLimitsKey(
  choice: { provider: string; agent: string },
  providers: Provider[],
): string | undefined {
  if (
    choice.provider &&
    providers.find((p) => p.id === choice.provider)?.kind !== ProviderKind.ACCOUNT
  )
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

// accountLimits is what was seen of an account provider's plan.
export function accountLimits(limits: PlanLimits, p: Provider): ProviderLimits | undefined {
  return p.kind === ProviderKind.ACCOUNT ? limits.get(limitsId(p.id, "")) : undefined;
}

// An observed rejection takes priority; within either set, highest usage wins.
export function tightestWindow(row: ProviderLimits | undefined): LimitWindow | undefined {
  let best: LimitWindow | undefined;
  for (const window of row?.windows ?? []) {
    if (window.usedFraction === undefined) continue;
    const reached = window.status === LimitStatus.REACHED;
    const bestReached = best?.status === LimitStatus.REACHED;
    if (
      !best ||
      (reached && !bestReached) ||
      (reached === bestReached && window.usedFraction > best.usedFraction!)
    )
      best = window;
  }
  return best;
}

export const limitPercent = (fraction: number) =>
  new Intl.NumberFormat(undefined, { style: "percent", maximumFractionDigits: 0 }).format(fraction);

export function limitFreshness(observedMs: bigint, now: number): string {
  if (observedMs === 0n) return t("limits.unknown");
  const minutes = Math.floor(Math.max(0, now - Number(observedMs)) / 60_000);
  if (minutes === 0) return t("limits.now");
  if (minutes < 60) return t("limits.minutesAgo", { n: String(minutes) });
  if (minutes < 24 * 60) return t("limits.hoursAgo", { n: String(Math.floor(minutes / 60)) });
  return t("limits.daysAgo", { n: String(Math.floor(minutes / (24 * 60))) });
}

// Observations older than this are shown with their age.
export const staleAfterMs = 15 * 60_000;

// limitResetIn says how long until a window resets, in its two largest
// units, "—" once it is due: a passed reset says nothing about the window
// until it is observed again.
export function limitResetIn(ms: bigint, now: number): string {
  const minutes = Math.ceil((Number(ms) - now) / 60_000);
  if (ms === 0n || minutes <= 0) return t("limits.unknown");
  const unit = (key: "limits.minutes" | "limits.hours" | "limits.days", n: number) =>
    t(key, { n: String(n) });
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
export function limitReset(ms: bigint, now: number, locale?: string): string {
  if (ms === 0n) return t("limits.unknown");
  const sameDay = new Date(Number(ms)).toDateString() === new Date(now).toDateString();
  return new Intl.DateTimeFormat(locale, {
    ...(sameDay ? {} : { month: "numeric", day: "numeric", weekday: "short" }),
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(Number(ms));
}
