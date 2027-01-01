import { expect, open, test } from "nsh/test";

const capture = false;

type ProbeStats = {
  scenario: string;
  sent: string[];
  online: boolean;
  pings: number;
};

async function openScenario(
  scenario: string,
  opts: { width?: number; height?: number; scheme?: "light" | "dark" } = {},
) {
  const app = await open("./A2uiProbe.tsx", {
    platform: "macos",
    width: opts.width ?? 960,
    height: opts.height ?? 760,
    storage: {
      scenario,
      ...(opts.scheme ? { scheme: opts.scheme } : {}),
    },
  });
  await app.waitUntil(() => app.storage().ready === "yes", { timeout: 10000 });
  return app;
}

function stats(app: Awaited<ReturnType<typeof openScenario>>): ProbeStats {
  return JSON.parse(app.storage()["a2ui-stats"] ?? "{}") as ProbeStats;
}

test("normal selection and form input immediately marks card answered and sends via existing channel", async () => {
  const app = await openScenario("normal", { scheme: "light" });
  await app.waitFor("text:Ready to release acme-app v2.4?");

  if (capture) {
    await app.wait(250);
    await app.screenshot(".nsh/a2ui-light.png");
  }

  await app.press("id:a2ui:deploy_card:target:production");
  await app.press("id:a2ui:deploy_card:notify");
  await app.type("id:a2ui:deploy_card:notes", "Smoke passed");
  await app.press("id:a2ui:deploy_card:deploy_btn");

  await app.waitFor(
    "text:Selected: Deploy (Release target: Production, Release note: Smoke passed, Notify release channel: Yes)",
  );
  await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 5000 });
  expect(stats(app).sent[0]).toBe(
    "Selected: Deploy (Release target: Production, Release note: Smoke passed, Notify release channel: Yes)",
  );
  expect(app.enabled("id:a2ui:deploy_card:deploy_btn")).toBe(false);
});

test("renders partial data arriving before components and updates once components arrive", async () => {
  const app = await openScenario("partial");
  await app.waitFor("text:Waiting for card content…");
  await app.press("id:probe-finish-partial");
  await app.waitFor("text:Select database region");
  await app.press("id:a2ui:partial_card:go");
  await app.waitFor("text:Selected: Use eu-west");
  await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 5000 });
  expect(stats(app).sent[0]).toBe("Selected: Use eu-west");
});

test("unknown component renders single-line notice without breaking card or conversation", async () => {
  const app = await openScenario("unknown");
  await app.waitFor("text:Choose backup policy");
  await app.waitFor("text:Unsupported component: Video");
  await app.waitFor("text:Conversation continues normally below.");
  await app.press("id:a2ui:unknown_card:ok");
  await app.waitFor("text:Selected: Daily backup");
});

test("bad JSON renders safe fallback notice without breaking conversation", async () => {
  const app = await openScenario("bad-json");
  await app.waitFor("text:Following message still renders cleanly.");
  expect(app.texts().some((t) => t.includes("Could not display interactive card"))).toBe(true);
});

test("cyclic and oversized payloads are blocked safely while keeping transcript healthy", async () => {
  const app = await openScenario("cycle-oversized");
  await app.waitFor("text:Transcript remains healthy.");
  const texts = app.texts();
  expect(texts.some((t) => t.includes("component cycle detected"))).toBe(true);
  expect(texts.some((t) => t.includes("byte limit"))).toBe(true);
});

test("repeated rapid clicks submit only once", async () => {
  const app = await openScenario("duplicate");
  await app.waitFor("id:a2ui:deploy_card:deploy_btn");
  await app.press("id:a2ui:deploy_card:deploy_btn");
  await app.waitFor("text:Selected: Deploy (Release target: Staging, Notify release channel: No)");
  // Clicking the other button or same button again must not submit a second reply.
  expect(app.enabled("id:a2ui:deploy_card:deploy_btn")).toBe(false);
  expect(app.enabled("id:a2ui:deploy_card:cancel_btn")).toBe(false);
  await app.wait(150);
  expect(stats(app).sent.length).toBe(1);
});

test("disconnected send shows failure state and retries cleanly after reconnect", async () => {
  const app = await openScenario("offline-retry");
  await app.waitFor("id:a2ui:deploy_card:deploy_btn");
  await app.press("id:a2ui:deploy_card:deploy_btn");
  await app.waitFor("text:Node is disconnected");
  await app.waitFor("id:a2ui-retry:call-c1:deploy_card");
  expect(stats(app).sent.length).toBe(0);

  await app.press("id:probe-reconnect");
  await app.press("id:a2ui-retry:call-c1:deploy_card");
  await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 5000 });
  await app.waitUntil(() => app.count("id:a2ui-retry:call-c1:deploy_card") === 0, {
    timeout: 5000,
  });
});

test("hanging Node never freezes UI and blocks duplicate submission", async () => {
  const app = await openScenario("hang");
  await app.waitFor("id:a2ui:deploy_card:deploy_btn");
  await app.press("id:a2ui:deploy_card:deploy_btn");
  await app.waitFor("text:Sending in background…");
  expect(app.enabled("id:a2ui:deploy_card:deploy_btn")).toBe(false);
  // UI stays immediately interactive while send promise never resolves.
  await app.press("id:probe-ping");
  await app.waitFor("text:Ping 1");
  expect(stats(app).sent.length).toBe(1);
});

test("reopening on another device shows card as already answered and locked", async () => {
  const app = await openScenario("reopen-answered");
  await app.waitFor("text:Ready to release acme-app v2.4?");
  await app.waitFor("text:Selected: Deploy (target: Production; notify: Yes; note: Smoke passed)");
  await app.waitFor("text:Answered");
  expect(app.enabled("id:a2ui:deploy_card:deploy_btn")).toBe(false);
  expect(app.enabled("id:a2ui:deploy_card:cancel_btn")).toBe(false);
});

test("view-only guest sees card in read-only mode and cannot submit", async () => {
  const viewGuest = await openScenario("guest-view");
  await viewGuest.waitFor("text:Ready to release acme-app v2.4?");
  await viewGuest.waitFor("text:View-only");
  for (const id of ["deploy_btn", "cancel_btn", "notes", "notify", "target:production"]) {
    expect(viewGuest.enabled(`id:a2ui:deploy_card:${id}`)).toBe(false);
  }
  expect(stats(viewGuest).sent.length).toBe(0);
});

test("renders dark desktop layout cleanly", async () => {
  const dark = await openScenario("normal", { width: 960, height: 760, scheme: "dark" });
  await dark.waitFor("text:Ready to release acme-app v2.4?");
  if (capture) {
    await dark.wait(250);
    await dark.screenshot(".nsh/a2ui-dark.png");
  }
});

test("renders mobile width layout cleanly", async () => {
  const mobile = await openScenario("normal", { width: 390, height: 760, scheme: "light" });
  await mobile.waitFor("text:Ready to release acme-app v2.4?");
  if (capture) {
    await mobile.wait(250);
    await mobile.screenshot(".nsh/a2ui-mobile.png");
  }
});

test("remote and local queued selections lock until the queue is cancelled", async () => {
  const app = await openScenario("queue");
  const button = "id:a2ui:deploy_card:deploy_btn";
  await app.waitFor(button);
  await app.press("id:remote");
  await app.waitUntil(() => app.texts().includes("Selected: Production"), { timeout: 1500 });
  expect(app.enabled(button)).toBe(false);
  await app.press("id:cancel");
  await app.waitUntil(() => app.enabled(button), { timeout: 1500 });
  await app.press(button);
  await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 1500 });
  await app.press("id:cancel");
  await app.waitUntil(() => app.enabled(button), { timeout: 1500 });
});

for (const kind of ["table", "line", "bar"]) {
  for (const view of ["light", "dark", "mobile"]) {
    test(`native ${kind} stays readable in ${view}`, async () => {
      const app = await openScenario(kind, {
        width: view === "mobile" ? 390 : 960,
        height: view === "mobile" ? 960 : 940,
        scheme: view === "dark" ? "dark" : "light",
      });
      await app.waitFor("text:AI card");
      const words = app.texts();
      expect(words).toContain(
        kind === "table"
          ? "Regional delivery report"
          : kind === "line"
            ? "Monthly active teams"
            : "Net change in orders",
      );
      expect(words).not.toContain("Text-only report");
      expect(words.some((s) => s.includes(kind === "table" ? "Central" : "Jun"))).toBe(true);
      if (capture) {
        await app.wait(320);
        await app.screenshot(`.nsh/${kind}-${view}.png`);
      }
    });
  }
}

test("the largest data views keep the conversation responsive", async () => {
  const app = await openScenario("performance");
  await app.waitFor("text:Ready");
  for (const kind of ["table", "chart"]) {
    const start = performance.now();
    await app.press(`id:measure-${kind}`);
    const elapsed = performance.now() - start;
    expect(
      app.texts().some((t) => t.includes(kind === "table" ? "Distribution route 40" : "Period 64")),
    ).toBe(true);
    await app.wait(300);
    await app.press("id:probe-ping");
    console.log(`DATA_REPORT ${kind} press_to_settle_ms=${elapsed.toFixed(2)}`);
  }
  expect(stats(app).pings).toBe(2);
});

test("a cancel button cannot speak hidden text for the user", async () => {
  const app = await openScenario("normal");
  await app.waitFor("text:Skip for now");
  await app.press("id:a2ui:deploy_card:cancel_btn");
  await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 1500 });
  expect(stats(app).sent[0]).toBe("Selected: Skip for now");
});

for (const status of ["pending", "uncertain", "rejected"]) {
  test(`remount restores ${status} and blocks another click`, async () => {
    const app = await openScenario(status);
    await app.waitFor("id:a2ui:deploy_card:deploy_btn");
    const label =
      status === "pending" ? "Sending" : status === "uncertain" ? "Uncertain" : "Not sent";
    await app.press("id:a2ui:deploy_card:deploy_btn");
    await app.waitFor(`text:${label}`);
    await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 2000 });
    expect(stats(app).sent[0]).toBe(
      "Selected: Deploy (Release target: Staging, Notify release channel: No)",
    );
    await app.press("id:remount");
    await app.waitFor("text:Away");
    await app.press("id:remount");
    await app.waitFor(`text:${label}`);
    expect(app.enabled("id:a2ui:deploy_card:deploy_btn")).toBe(false);
    expect(app.count("id:a2ui-retry:call-c1:deploy_card")).toBe(status === "rejected" ? 1 : 0);
    if (status === "rejected") {
      await app.press("id:a2ui-edit:call-c1:deploy_card");
      await app.waitUntil(() => app.enabled("id:a2ui:deploy_card:deploy_btn"), { timeout: 1500 });
    }
    expect(stats(app).sent.length).toBe(1);
  });
}

test("twenty mounted cards ignore a streaming sibling and isolate an answer", async () => {
  const app = await openScenario("many", { width: 800, height: 6200 });
  await app.waitFor("text:Option 19");
  const sample = async () => {
    await app.press("id:sample");
    const data = JSON.parse(app.storage().counts ?? "{}") as {
      parses: number;
      renders: string[];
      tick: number;
    };
    console.log(
      "CARD_COUNTS",
      data.parses,
      data.renders.length,
      new Set(data.renders).size,
      data.tick,
    );
    return data;
  };
  const initial = await sample();
  expect(initial.parses).toBe(20);
  expect(new Set(initial.renders).size).toBe(20);
  for (let i = 0; i < 12; i++) await app.press("id:stream");
  await app.waitFor("text:Part 12");
  const stable = await sample();
  expect(stable.parses).toBe(0);
  expect(stable.renders.length).toBe(0);
  await app.press("id:a2ui:choice-7:root");
  await app.waitFor("text:Selected: Option 7");
  const click = await sample();
  expect(click.parses).toBe(0);
  expect([...new Set(click.renders)]).toEqual(["call-choice-7"]);
});

for (const scheme of ["light", "dark"] as const) {
  for (const scenario of ["limit", "update", "rejected", "uncertain", "pending", "answered"]) {
    test(`${scenario} feedback in ${scheme} mode`, async () => {
      const app = await openScenario(scenario, { scheme, width: 650, height: 810 });
      if (scenario === "limit") {
        await app.waitFor("text:Submit notes");
        await app.press("id:a2ui:notes:go");
        await app.waitFor("text:Form exceeds 128 KiB. Shorten your answers and try again.");
        expect(stats(app).sent.length).toBe(0);
      } else {
        await app.waitFor("text:Ready to release acme-app v2.4?");
        if (scenario === "update") {
          await app.waitFor("text:Update skipped. The card would exceed 32 KiB.");
          expect(app.enabled("id:a2ui:deploy_card:deploy_btn")).toBe(true);
        } else {
          await app.press("id:a2ui:deploy_card:deploy_btn");
          await app.waitFor(
            "text:Selected: Deploy (Release target: Staging, Notify release channel: No)",
          );
          await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 2000 });
          expect(stats(app).sent[0]).toBe(
            "Selected: Deploy (Release target: Staging, Notify release channel: No)",
          );
          const label =
            scenario === "answered"
              ? "Answered"
              : scenario === "uncertain"
                ? "Uncertain"
                : scenario === "pending"
                  ? "Sending"
                  : "Not sent";
          await app.waitFor(`text:${label}`);
          if (scenario === "uncertain") {
            await app.waitFor("id:pending-message:uncertain");
            expect(app.texts().includes("Not sent")).toBe(false);
            expect(app.texts().filter((t) => t === "Uncertain").length).toBe(2);
          }
        }
      }
      if (capture) {
        await app.wait(260);
        await app.screenshot(`.nsh/a2ui-${scenario}-${scheme}.png`);
      }
    });
  }
}

for (const [scenario, expected] of [
  ["normal", "Release target: Staging, Notify release channel: No"],
  ["prefilled", "Release target: Staging, Release note: unchanged, Notify release channel: No"],
  ["unmatched", "Notify release channel: No"],
  ["filter", "Notify release channel: No"],
  ["controls", "Release target: Staging, Notify release channel: Yes"],
] as const) {
  test(`submit the current visible states from ${scenario} without reselecting defaults`, async () => {
    const app = await openScenario(scenario);
    await app.waitFor("id:a2ui:deploy_card:deploy_btn");
    if (scenario === "controls") {
      await app.waitFor("text:Staging");
      expect(app.count("id:a2ui:deploy_card:target:production")).toBe(0);
    }
    if (scenario === "filter") {
      await app.type("id:a2ui:deploy_card:target:filter", "Production");
      expect(app.count("id:a2ui:deploy_card:target:staging")).toBe(0);
    }
    await app.press("id:a2ui:deploy_card:deploy_btn");
    await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 1500 });
    expect(stats(app).sent[0]).toBe(`Selected: Deploy (${expected})`);
  });
}

for (const status of ["uncertain", "stale", "remote", "two"]) {
  test(`review and clear a durable ${status} reply without hiding another write`, async () => {
    const app = await openScenario(`outbox-${status}`, { height: 1060 });
    const go = "id:a2ui:deploy_card:deploy_btn";
    await app.waitFor(go);
    const uncertain = status === "uncertain" || status === "stale";
    const id = `id:pending-message:${uncertain ? "uncertain" : "failed"}`;
    expect(app.count(id)).toBe(1);
    if (uncertain) {
      expect(app.texts().includes("Not sent")).toBe(false);
      expect(app.texts().filter((t) => t === "Uncertain").length).toBe(2);
      await app.press("role:button[Check again]");
      await app.waitFor("text:Ping 1");
      expect(app.count("id:a2ui-retry:call-c1:deploy_card")).toBe(0);
    }
    await app.press("role:button[Dismiss notice]");
    await app.waitUntil(() => app.count(id) === 0, { timeout: 2000 });
    expect(app.enabled(go)).toBe(uncertain);
    if (status === "remote") expect(app.texts()).toContain("Selected: Other device");
    expect(stats(app).sent.length).toBe(0);
  });
}
test("radio choices without display labels are neither visible nor submitted", async () => {
  const app = await openScenario("labels");
  await app.waitFor("text:Staging");
  expect(app.count("id:a2ui:deploy_card:target:opaque")).toBe(0);
  expect(app.count("id:a2ui:deploy_card:target:blank")).toBe(0);
  await app.press("id:a2ui:deploy_card:target:production");
  await app.press("id:a2ui:deploy_card:deploy_btn");
  await app.waitFor(
    "text:Selected: Deploy (Release target: Production, Notify release channel: No)",
  );
});
test("an invalid merged graph preserves the last form and allows the next valid update", async () => {
  const app = await openScenario("invalid-merge");
  expect(app.texts()).toContain("Ready to release acme-app v2.4?");
  expect(app.texts().some((t) => t.includes("Update skipped"))).toBe(true);
  await app.press("id:a2ui:deploy_card:deploy_btn");
  await app.waitFor(
    "text:Selected: Deploy (Release target: Production, Notify release channel: No)",
  );
});
for (const view of ["light", "dark", "mobile"]) {
  test(`a tall card identifies itself beside its final actions in ${view}`, async () => {
    const app = await openScenario("tall", {
      width: view === "mobile" ? 390 : 720,
      height: 700,
      scheme: view === "dark" ? "dark" : "light",
    });
    const go = "id:a2ui:deploy_card:deploy_btn";
    await app.waitFor(go);

    await app.wait(300);
    const mark = `${go}:origin`;
    expect(app.count(mark)).toBe(1);
    expect(app.texts().filter((t) => t === "AI card").length).toBe(2);
    const badge = app.layout(mark)!;
    const deny = app.layout("id:a2ui:deploy_card:cancel_btn")!;
    const approve = app.layout(go)!;
    expect(badge.x).toBeGreaterThan(0);
    expect(badge.x + badge.width).toBeLessThanOrEqual(deny.x);
    for (const b of [deny, approve]) {
      expect(Math.abs(badge.y + badge.height / 2 - b.y - b.height / 2)).toBeLessThan(1.5);
    }
    expect(app.layout(mark)!.y).toBeGreaterThan(0);
    expect(app.layout(mark)!.y + app.layout(mark)!.height).toBeLessThanOrEqual(700);

    if (capture) await app.screenshot(`.nsh/tall-${view}.png`);
    await app.press(go);
    await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 1800 });
    expect(stats(app).sent[0]).toBe("Selected: Approve");
  });
}

const layoutCases = ["a", "b", "c", "start", "center"] as const;
for (const layout of layoutCases) {
  for (const width of [390, 1040]) {
    for (const scheme of ["light", "dark"] as const) {
      if ((layout === "start" || layout === "center") && scheme === "dark") continue;
      test(`layout ${layout} keeps its actions visible at ${width} in ${scheme} and after resize`, async () => {
        const app = await openScenario(`layout-${layout}`, { width, height: 700, scheme });
        const prefix = "id:a2ui:deploy_card:";
        const buttons = [
          ["cancel_btn", layout === "c" ? "Preview" : "Cancel"],
          ["deploy_btn", layout === "c" ? "Publish" : "Deploy"],
        ] as const;
        const verify = (w: number) => {
          for (const [id, label] of buttons) {
            const selector = prefix + id;
            expect(app.count(selector)).toBe(1);
            expect(app.enabled(selector)).toBe(true);
            expect(app.texts()).toContain(label);
            const b = app.layout(selector)!;
            expect(b.width).toBeGreaterThan(38);
            expect(b.x >= 0 && b.x + b.width <= w + 0.5 && b.y >= 0 && b.y + b.height <= 700).toBe(
              true,
            );
            const mark = app.layout(
              layout === "c" ? `${selector}:origin` : `${prefix}deploy_btn:origin`,
            )!;
            expect(mark.width).toBeGreaterThan(35);
            expect(
              mark.x >= 0 &&
                mark.x + mark.width <= w + 0.5 &&
                mark.y >= 0 &&
                mark.y + mark.height <= 700,
            ).toBe(true);
          }
          expect(app.texts().filter((v) => v === "AI card").length).toBe(layout === "c" ? 3 : 2);
        };
        await app.wait(180);
        if (capture) await app.screenshot(`.nsh/layout-${layout}-${width}-${scheme}.png`);
        verify(width);
        if (!capture) {
          const other = width === 390 ? 1040 : 390;
          await app.setViewport(other, 700);
          await app.wait(100);
          verify(other);
        }
        const [id, label] = buttons[scheme === "light" ? 1 : 0];
        await app.press(prefix + id);
        await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 1800 });
        expect(stats(app).sent[0]).toBe(`Selected: ${label}`);
      });
    }
  }
}

for (const scheme of ["light", "dark"] as const) {
  test(`a narrow action keeps the badge above it and exposes the full title in ${scheme}`, async () => {
    const app = await openScenario("long-action", { width: 390, height: 700, scheme });
    const go = "id:a2ui:deploy_card:deploy_btn";
    const title = "Deploy to Staging and run the complete release checklist";
    await app.wait(250);
    if (capture) await app.screenshot(`.nsh/long-${scheme}.png`);
    const mark = app.layout(`${go}:origin`)!;
    const b = app.layout(go)!;
    expect(mark.x >= 0 && mark.x + mark.width <= 390).toBe(true);
    expect(mark.y + mark.height).toBeLessThanOrEqual(b.y);
    expect(b.x >= 0 && b.x + b.width <= 390 && b.height > 32).toBe(true);
    expect(app.enabled(go)).toBe(true);
    expect(app.texts()).toContain("Skip for now");
    expect(app.texts()).toContain(title);
    const text = app.layout(`text:${title}`)!;
    expect(text.height).toBeGreaterThan(25);
    expect(text.x >= b.x && text.x + text.width <= b.x + b.width + 1).toBe(true);
    expect(text.y >= b.y && text.y + text.height <= b.y + b.height + 1).toBe(true);
    await app.hover(go);
    await app.wait(350);
    expect(app.count(`${go}:hint`)).toBe(0);
    expect(app.texts().filter((v) => v === title).length).toBe(1);
    await app.press(go);
    await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 1800 });
    expect(stats(app).sent[0]).toBe(`Selected: ${title}`);
  });
}

for (const scheme of ["light", "dark"] as const) {
  test(`twenty long actions retain a visible origin at every scroll offset in ${scheme}`, async () => {
    const app = await openScenario("long-list", { width: 390, height: 500, scheme });
    const buttons = Array.from({ length: 20 }, (_, i) => `id:a2ui:deploy_card:choice-${i}`);
    await app.waitFor(buttons[19]!);
    await app.wait(300);
    const scroll = "id:transcript";
    const viewport = app.layout(scroll)!;
    const marks = buttons.map((id) => `${id}:origin`).filter((id) => app.count(id) === 1);
    const visibleMark = () =>
      marks.some((id) => {
        const b = app.layout(id)!;
        return (
          b.y >= viewport.y &&
          b.y + b.height <= viewport.y + viewport.height &&
          b.x >= 0 &&
          b.x + b.width <= 390
        );
      });
    if (capture) await app.screenshot(`.nsh/actions-bottom-${scheme}.png`);
    expect(visibleMark()).toBe(true);
    expect(marks.length).toBe(7);
    const bottom = app.layout(buttons[19]!)!;
    expect(bottom.y + bottom.height).toBeLessThanOrEqual(viewport.y + viewport.height + 1);
    const intervals = marks.map((id) => app.layout(id)!);
    // Consecutive fully-visible ranges overlap, covering even unsampled scroll offsets.
    for (const [i, mark] of intervals.entries()) {
      const next = intervals[i + 1];
      if (next) expect(next.y + next.height - mark.y).toBeLessThanOrEqual(viewport.height);
      expect(mark.y + mark.height).toBeLessThanOrEqual(app.layout(buttons[i * 3]!)!.y + 1);
    }
    for (let i = 0; i < buttons.length; i++) {
      const b = app.layout(buttons[i]!)!;
      expect(b.x >= 0 && b.x + b.width <= 390 && b.height > 32).toBe(true);
      expect(app.enabled(buttons[i]!)).toBe(true);
    }
    for (const [pos, amount] of [
      ["middle", -340],
      ["top", -5000],
      ["end", 5000],
    ] as const) {
      await app.scroll(scroll, amount);
      await app.wait(300);
      expect(visibleMark()).toBe(true);
      if (pos === "top") expect(app.layout(buttons[0]!)!.y).toBeGreaterThanOrEqual(viewport.y);
      if (pos === "middle")
        expect(app.layout(buttons[19]!)!.y).toBeGreaterThan(viewport.y + viewport.height);
      if (capture && pos !== "end") await app.screenshot(`.nsh/actions-${pos}-${scheme}.png`);
    }
    await app.press(buttons[19]!);
    await app.waitUntil(() => stats(app).sent.length === 1, { timeout: 1800 });
    expect(stats(app).sent[0]).toBe(
      "Selected: Review release 20 and publish this version to production",
    );
  });
}

for (const away of [true, false]) {
  test(`a card behind an upload ${away ? "requires confirmation after leaving the page" : "keeps a failed answer past fifteen seconds"}`, async () => {
    const app = await openScenario("upload", { width: 720, height: 950 });
    const button = "id:a2ui:deploy_card:deploy_btn";
    await app.waitFor(button);
    await app.press(button);
    if (away) {
      await app.press("id:open-page");
      await app.waitFor("text:Away");
    } else {
      await app.wait(15200);
      if (capture) await app.screenshot(".nsh/card-waiting.png");
      expect(app.texts()).toContain("Waiting for the previous message to finish…");
      expect(app.texts().includes("Uncertain")).toBe(false);
      expect(app.enabled(button)).toBe(false);
    }
    await app.press("id:release-upload");
    await app.waitUntil(() => app.storage().released === "yes", { timeout: 2000 });
    if (!away) await app.waitUntil(() => app.storage().refused === "yes", { timeout: 2000 });
    await app.wait(150);
    if (away) await app.press("id:open-page");
    await app.waitFor(button);
    await app.wait(150);
    expect(app.texts()).toContain("Not sent");
    expect(app.texts().includes("Uncertain")).toBe(false);
    expect(app.texts()).toContain(
      "Selected: Deploy (Release target: Staging, Notify release channel: No)",
    );
    expect(app.count("id:pending-message:failed")).toBe(0);
    if (capture) await app.screenshot(`.nsh/local-failure-${away ? "away" : "delayed"}.png`);
    if (away) {
      expect(app.storage().refused).toBeUndefined();
      expect(app.count("id:a2ui-edit:call-c1:deploy_card")).toBe(0);
      expect(app.count("id:a2ui-retry:call-c1:deploy_card")).toBe(0);
      await app.press("id:open-page");
      await app.waitFor("text:Away");
      await app.press("id:open-page");
      await app.waitFor(button);
      expect(app.enabled(button)).toBe(false);
      expect(app.storage().refused).toBeUndefined();
    } else {
      await app.press("id:a2ui-retry:call-c1:deploy_card");
      await app.waitFor("text:Answered");
      expect(app.count("id:a2ui-retry:call-c1:deploy_card")).toBe(0);
    }
  });
}
