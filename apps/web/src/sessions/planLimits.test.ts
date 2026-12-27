import { create } from "@bufbuild/protobuf";
import {
  AgentAccountSchema,
  LimitKind,
  LimitStatus,
  ProviderKind,
  ProviderLimitsSchema,
  ProviderSchema,
} from "@vandra/app";
import { expect, it, vi } from "vitest";
import {
  accountLimits,
  accountWindow,
  displayableWindow,
  limitFreshness,
  limitPercent,
  limitReset,
  limitResetIn,
  limitSummary,
  limitsFor,
  networkLimits,
  planLimitsKey,
  tightestWindow,
} from "./planLimits.ts";

it("chooses observed exhaustion before higher usage, ignoring unknown utilization", () => {
  const row = create(ProviderLimitsSchema, {
    windows: [
      { id: "unknown", status: LimitStatus.WARNING },
      { id: "five-hour", usedFraction: 0.82, status: LimitStatus.WARNING },
      { id: "weekly", usedFraction: 0.95, status: LimitStatus.OK },
    ],
  });
  expect(tightestWindow(row)?.id).toBe("weekly");
  expect(tightestWindow(row)?.status).toBe(LimitStatus.OK);
  row.windows[1]!.status = LimitStatus.REACHED;
  expect(tightestWindow(row)?.id).toBe("five-hour");
  row.windows[2]!.status = LimitStatus.REACHED;
  expect(tightestWindow(row)?.id).toBe("weekly");
  expect(
    tightestWindow(create(ProviderLimitsSchema, { windows: [{ status: LimitStatus.WARNING }] })),
  ).toBeUndefined();
  // Used up, though the agent did not say how much.
  expect(
    tightestWindow(
      create(ProviderLimitsSchema, { windows: [{ id: "five", status: LimitStatus.REACHED }] }),
    )?.id,
  ).toBe("five");
  expect(tightestWindow(undefined)).toBeUndefined();
});

it("keeps unmetered exhaustion alongside a measured window until reset", () => {
  const row = create(ProviderLimitsSchema, {
    windows: [
      { id: "week", usedFraction: 0.38 },
      { id: "five", status: LimitStatus.REACHED, resetsAtMs: 200n },
      { id: "unknown", status: LimitStatus.WARNING },
    ],
  });
  const active = (now: number) =>
    row.windows.filter((w) => displayableWindow(w, now)).map((w) => w.id);
  expect(active(199)).toEqual(["week", "five"]);
  expect(tightestWindow(row, 199)?.id).toBe("five");
  expect(active(200)).toEqual(["week"]);
  expect(tightestWindow(row, 200)?.id).toBe("week");
});

it("resolves session and draft provider keys without exposing endpoint limits", () => {
  const providers = [
    create(ProviderSchema, { id: "team", kind: ProviderKind.ACCOUNT }),
    create(ProviderSchema, { id: "api", kind: ProviderKind.ENDPOINT }),
  ];
  const home = { provider: "", agent: "claude" };
  const team = { provider: "team", agent: "claude" };
  expect(planLimitsKey(home, providers)).toBe("home:claude");
  expect(planLimitsKey({ provider: "", agent: "codex" }, providers)).toBe("home:codex");
  expect(planLimitsKey(team, providers)).toBe("team");
  const rows = new Map(
    ["home:claude", "team", "api"].map((provider) => [
      provider,
      create(ProviderLimitsSchema, { provider }),
    ]),
  );
  expect(limitsFor(rows, home, providers)?.provider).toBe("home:claude");
  expect(limitsFor(rows, team, providers)?.provider).toBe("team");
  expect(limitsFor(rows, { ...home, provider: "api" }, providers)).toBeUndefined();
  expect(limitsFor(rows, { ...home, provider: "gone" }, providers)).toBeUndefined();
  expect(limitsFor(new Map(), home, providers)).toBeUndefined();
  // A provider's own page shows an account's plan, never an endpoint's.
  expect(accountLimits(rows, providers[0]!)?.provider).toBe("team");
  expect(accountLimits(rows, providers[1]!)).toBeUndefined();
});

it("formats freshness without implying that an observation recovered", () => {
  const now = 1_800_000_000_000;
  expect(limitFreshness(BigInt(now - 120_000), now)).toBe("2m ago");
  expect(limitFreshness(BigInt(now - 7_200_000), now)).toBe("2h ago");
  expect(limitFreshness(BigInt(now - 172_800_000), now)).toBe("2d ago");
  expect(limitFreshness(BigInt(now + 60_000), now)).toBe("now");
  expect(limitFreshness(0n, now)).toBe("—");
  expect(limitPercent(1.2)).toBe("120%");
});

it("formats resets in the browser's local zone, leaving unknown times unknown", () => {
  vi.stubEnv("TZ", "America/Los_Angeles");
  try {
    const reset = BigInt(Date.parse("2026-11-19T16:00:00Z"));
    expect(limitReset(reset, Date.parse("2026-11-17T16:00:00Z"), "en-GB")).toBe("Thu 19/11, 08:00");
    expect(limitReset(reset, Date.parse("2026-11-19T09:00:00Z"), "en-GB")).toBe("08:00");
    // UTC dates differ here, but both instants are November 19 locally.
    expect(limitReset(reset, Date.parse("2026-11-20T07:59:00Z"), "en-GB")).toBe("08:00");
    // Crossing local midnight restores the date for an older observation too.
    expect(limitReset(reset, Date.parse("2026-11-20T08:00:00Z"), "en-GB")).toBe("Thu 19/11, 08:00");
    expect(limitReset(0n, 0, "en-GB")).toBe("—");
  } finally {
    vi.unstubAllEnvs();
  }
});

it("counts down to a reset and stops claiming one once it is due", () => {
  const now = 1_800_000_000_000;
  const at = (minutes: number) => BigInt(now + minutes * 60_000);
  expect(limitResetIn(at(45), now)).toBe("45m");
  expect(limitResetIn(at(150), now)).toBe("2h 30m");
  expect(limitResetIn(at(180), now)).toBe("3h");
  expect(limitResetIn(at(47 * 60), now)).toBe("1d 23h");
  expect(limitResetIn(at(5 * 24 * 60 + 30), now)).toBe("5d");
  expect(limitResetIn(BigInt(now + 1), now)).toBe("1m");
  expect(limitResetIn(at(59), now)).toBe("59m");
  expect(limitResetIn(at(60), now)).toBe("1h");
  expect(limitResetIn(at(24 * 60 - 1), now)).toBe("23h 59m");
  expect(limitResetIn(at(24 * 60), now)).toBe("1d");
  expect(limitResetIn(at(0), now)).toBe("—");
  expect(limitResetIn(at(-1), now)).toBe("—");
  expect(limitResetIn(0n, now)).toBe("—");
});

it("shows an account's windows as the latest machine saw them, a sign-in as its own machine's", () => {
  const row = (provider: string, windows: [string, number, bigint][]) =>
    create(ProviderLimitsSchema, {
      provider,
      windows: windows.map(([id, usedFraction, observedAtMs]) => ({
        id,
        usedFraction,
        observedAtMs,
      })),
    });
  const here = new Map([
    ["acct", row("acct", [["week", 0.35, 300n]])],
    ["home:claude", row("home:claude", [["week", 0.1, 100n]])],
  ]);
  const there = new Map([
    [
      "acct",
      row("acct", [
        ["week", 0.02, 100n],
        ["five", 0.5, 200n],
      ]),
    ],
    ["other", row("other", [["week", 0.3, 50n]])],
    ["home:claude", row("home:claude", [["week", 0.9, 400n]])],
  ]);
  const merged = networkLimits(here, [there]);
  const used = (id: string) => merged.get(id)?.windows.map((w) => [w.id, w.usedFraction]);
  // The latest of each window, wherever seen; another machine's alone too.
  expect(used("acct")).toEqual([
    ["week", 0.35],
    ["five", 0.5],
  ]);
  expect(used("other")).toEqual([["week", 0.3]]);
  // Another machine's own sign-in is not this one's.
  expect(used("home:claude")).toEqual([["week", 0.1]]);
});

it("shows each account of one agent its own plan, one used up as such, none as unknown", () => {
  vi.stubEnv("TZ", "UTC");
  try {
    const now = Date.parse("2026-11-19T20:00:00Z");
    const reset = BigInt(Date.parse("2026-11-19T23:00:00Z"));
    const providers = ["a", "b", "c", "d"].map((id) =>
      create(ProviderSchema, { id, kind: ProviderKind.ACCOUNT }),
    );
    const window = (
      kind: LimitKind,
      usedFraction: number,
      status: LimitStatus,
      resetsAtMs = reset,
    ) => ({
      id: String(kind),
      kind,
      label: "x",
      usedFraction,
      status,
      resetsAtMs,
    });
    const limits = new Map([
      [
        "a",
        create(ProviderLimitsSchema, {
          provider: "a",
          windows: [window(LimitKind.WEEK, 0.95, LimitStatus.WARNING, reset + 86_400_000n)],
        }),
      ],
      [
        "b",
        create(ProviderLimitsSchema, {
          provider: "b",
          windows: [
            window(LimitKind.FIVE_HOUR, 1, LimitStatus.REACHED),
            window(LimitKind.WEEK, 0.3, LimitStatus.OK),
          ],
        }),
      ],
      [
        "c",
        create(ProviderLimitsSchema, {
          provider: "c",
          windows: [
            // Reset since it was seen: says nothing now.
            window(LimitKind.FIVE_HOUR, 0.99, LimitStatus.WARNING, BigInt(now - 60_000)),
            window(LimitKind.WEEK, 0.15, LimitStatus.OK),
          ],
        }),
      ],
      // The agent's own sign-in, used up, is no account's.
      [
        "home:claude",
        create(ProviderLimitsSchema, {
          windows: [window(LimitKind.FIVE_HOUR, 1, LimitStatus.REACHED)],
        }),
      ],
    ]);
    const shown = (provider: string) => {
      const w = accountWindow(limits, { agent: "claude", provider }, providers, now);
      return w ? limitSummary(w, now) : w;
    };
    expect(shown("a")).toBe("Week 95%");
    expect(shown("b")).toBe("5h full · back 23:00");
    expect(shown("c")).toBe("Week 15%");
    expect(shown("d")).toBeNull();
    // Used up by its share alone, though the agent did not say so.
    limits.get("a")!.windows[0]!.usedFraction = 1;
    expect(shown("a")).toMatch(/^Week full · back .+23:00$/);
  } finally {
    vi.unstubAllEnvs();
  }
});

it("resolves and isolates plan limits for local agent accounts", () => {
  const acct = create(ProviderSchema, {
    id: "agy-acct-1",
    kind: ProviderKind.AGENT_ACCOUNT,
    local: true,
    agent: "agy-acp",
  });
  const rows = new Map([
    [
      "home:agy-acp",
      create(ProviderLimitsSchema, {
        provider: "home:agy-acp",
        windows: [{ id: "pro", label: "Pro", usedFraction: 0.9, status: LimitStatus.WARNING }],
      }),
    ],
    [
      "agy-acct-1",
      create(ProviderLimitsSchema, {
        provider: "agy-acct-1",
        windows: [{ id: "pro", label: "Pro", usedFraction: 0.2, status: LimitStatus.OK }],
      }),
    ],
  ]);
  expect(planLimitsKey({ agent: "agy-acp", provider: "agy-acct-1" }, [acct])).toBe("agy-acct-1");
  expect(accountLimits(rows, acct)?.provider).toBe("agy-acct-1");
  expect(
    limitsFor(rows, { agent: "agy-acp", provider: "agy-acct-1" }, [acct])?.windows[0]?.usedFraction,
  ).toBe(0.2);
  expect(
    limitsFor(rows, { agent: "agy-acp", provider: "" }, [acct])?.windows[0]?.usedFraction,
  ).toBe(0.9);
  expect(
    accountWindow(rows, { agent: "agy-acp", provider: "agy-acct-1" }, [acct])?.usedFraction,
  ).toBe(0.2);
});

it("marks an unreported sign-in as unknown even when another account has usage", () => {
  const choice = { provider: "", agent: "claude" };
  const rows = new Map([
    [
      "account",
      create(ProviderLimitsSchema, { provider: "account", windows: [{ usedFraction: 0.59 }] }),
    ],
  ]);
  expect(accountWindow(rows, choice, [])).toBeNull();
  rows.set("home:claude", create(ProviderLimitsSchema, { windows: [{ usedFraction: 0 }] }));
  expect(accountWindow(rows, choice, [])?.usedFraction).toBe(0);
});

it("distinguishes a missing plan reading from a sign-in without a subscription", () => {
  const own = (agent: string, label: string) =>
    accountWindow(
      new Map(),
      { agent, provider: "", account: create(AgentAccountSchema, { label }) },
      [],
    );
  expect(own("claude", "Claude Pro")).toBeNull();
  expect(own("pi", "Provider (sign-in)")).toBeUndefined();
  expect(own("claude", "API key")).toBeUndefined();
  expect(own("codex", "API key")).toBeUndefined();
  expect(own("agy-acp", "Gemini API key")).toBeUndefined();
});

it("uses a named provider's subscription independently of the agent's sign-in", () => {
  const key = create(AgentAccountSchema, { label: "API key" });
  const providers = [
    create(ProviderSchema, { id: "team", kind: ProviderKind.ACCOUNT }),
    create(ProviderSchema, { id: "key", kind: ProviderKind.AGENT_ACCOUNT, account: key }),
    create(ProviderSchema, { id: "relay", kind: ProviderKind.ENDPOINT }),
  ];
  const choice = { agent: "claude", provider: "team", account: key };
  expect(accountWindow(new Map(), choice, providers)).toBeNull();
  expect(
    accountWindow(new Map(), { ...choice, provider: "key", account: undefined }, providers),
  ).toBeUndefined();
  const relay = { ...choice, provider: "relay", account: undefined };
  expect(accountWindow(new Map(), relay, providers)).toBeUndefined();
  expect(accountWindow(new Map(), relay, [])).toBeUndefined();
});
