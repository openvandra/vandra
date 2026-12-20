import { type UnpricedCounts, UnpricedReason } from "@vandra/app";
import { type MessageKey, t } from "../shared/messages.ts";

// Unpriced counts requests not priced, by why: through an endpoint whose
// prices are not set, cache writes of a lifetime the record does not say,
// a speed the prices do not cover, or else a model without a price.
export interface Unpriced {
  endpoint: number;
  cacheLifetime: number;
  speed: number;
  model: number;
}

export const noUnpriced: Unpriced = { endpoint: 0, cacheLifetime: 0, speed: 0, model: 0 };

// unpricedOf splits n requests not priced by why; those the Node gives no
// reason for are the model's.
export function unpricedOf(n: bigint, why: UnpricedCounts | undefined): Unpriced {
  const endpoint = Number(why?.endpoint ?? 0n);
  const cacheLifetime = Number(why?.cacheLifetime ?? 0n);
  const speed = Number(why?.speed ?? 0n);
  return {
    endpoint,
    cacheLifetime,
    speed,
    model: Math.max(0, Number(n) - endpoint - cacheLifetime - speed),
  };
}

export const plusUnpriced = (a: Unpriced, b: Unpriced): Unpriced => ({
  endpoint: a.endpoint + b.endpoint,
  cacheLifetime: a.cacheLifetime + b.cacheLifetime,
  speed: a.speed + b.speed,
  model: a.model + b.model,
});

const field = (r: UnpricedReason | undefined): keyof Unpriced => {
  switch (r) {
    case UnpricedReason.ENDPOINT:
      return "endpoint";
    case UnpricedReason.CACHE_LIFETIME:
      return "cacheLifetime";
    case UnpricedReason.SPEED:
      return "speed";
  }
  return "model";
};

// countReason counts one more request not priced for a reason, none
// given counting as the model's.
export const countReason = (u: Unpriced, r: UnpricedReason | undefined): Unpriced => ({
  ...u,
  [field(r)]: u[field(r)] + 1,
});

const keys: Record<keyof Unpriced, MessageKey> = {
  endpoint: "usage.whyEndpoint",
  cacheLifetime: "usage.whyCacheLifetime",
  model: "usage.whyModel",
  speed: "usage.whySpeed",
};

// reasonText words why one request is not priced.
export const reasonText = (r: UnpricedReason) => t(keys[field(r)]);

// reasons are the reasons with any requests, each worded, and its count.
export const reasons = (u: Unpriced): { label: string; n: number }[] =>
  (Object.keys(keys) as (keyof Unpriced)[])
    .filter((k) => u[k] > 0)
    .map((k) => ({ label: t(keys[k]), n: u[k] }));

// whyText words the reasons with any requests and their counts, as
// "Custom endpoint (no prices set) 3 · Model has no price 1".
export const whyText = (u: Unpriced) =>
  reasons(u)
    .map(({ label, n }) => t("usage.whyCount", { reason: label, n }))
    .join(" · ");
