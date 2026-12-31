import { expect, open, test } from "nsh/test";

function openProbe(mode: string, width: number, height: number) {
  return open("./PermissionScrollProbe.tsx", {
    platform: "macos",
    width,
    height,
    storage: { mode, scheme: "light" },
  });
}

function inside(box: { y: number; height: number }, top: number, bottom: number) {
  return box.y >= top - 1 && box.y + box.height <= bottom + 1;
}

for (const [width, height] of [
  [390, 844],
  [390, 500],
  [844, 390],
  [1000, 520],
] as const) {
  test(`long permission card scrolls to the last line with buttons reachable at ${width}x${height}`, async () => {
    const app = await openProbe("long-permission", width, height);
    await app.waitFor("id:permission-request");
    await app.waitFor("id:answer-allow-once");
    await app.wait(250);

    const header = app.layout("id:permission-request:header")!;
    const scroll = app.layout("id:permission-request:scroll")!;
    const allow = app.layout("id:answer-allow-once")!;
    const deny = app.layout("id:answer-deny")!;

    expect(inside(header, 0, height)).toBe(true);
    expect(inside(allow, 0, height)).toBe(true);
    expect(inside(deny, 0, height)).toBe(true);
    expect(scroll.y + scroll.height).toBeLessThanOrEqual(allow.y + 1);

    await app.scroll("id:permission-request:scroll", 4000);
    await app.waitUntil(() => {
      const last = app.layout("text:LAST_INPUT_LINE");
      const vp = app.layout("id:permission-request:scroll");
      return Boolean(last && vp && inside(last, vp.y, vp.y + vp.height));
    });

    const headerAfter = app.layout("id:permission-request:header")!;
    expect(Math.abs(headerAfter.y - header.y)).toBeLessThan(1);
    expect(inside(app.layout("id:answer-allow-once")!, 0, height)).toBe(true);

    await app.press("id:answer-allow-once");
    await app.waitUntil(() => app.storage().answered === "allow-once");
    expect(app.storage().answered).toBe("allow-once");
  });

  test(`long question card scrolls to the last choice while actions stay reachable at ${width}x${height}`, async () => {
    const app = await openProbe("long-question", width, height);
    await app.waitFor("id:questions-request");
    await app.waitFor("role:button[Send answers]");
    await app.wait(250);

    const header = app.layout("id:questions-request:header")!;
    const scroll = app.layout("id:questions-request:scroll")!;
    const submit = app.layout("role:button[Send answers]")!;
    const decline = app.layout("role:button[Decline to answer]")!;

    expect(inside(header, 0, height)).toBe(true);
    expect(inside(submit, 0, height)).toBe(true);
    expect(inside(decline, 0, height)).toBe(true);
    expect(scroll.y + scroll.height).toBeLessThanOrEqual(submit.y + 1);

    await app.scroll("id:questions-request:scroll", 3000);
    await app.waitUntil(() => {
      const last = app.layout("id:question-pick-Option 16");
      const vp = app.layout("id:questions-request:scroll");
      return Boolean(last && vp && inside(last, vp.y, vp.y + vp.height));
    });

    await app.press("id:question-pick-Option 16");
    await app.press("role:button[Send answers]");
    await app.waitUntil(() => Boolean(app.storage().answered));
    expect(JSON.parse(app.storage().answered)).toEqual([
      { questionId: "pick", choices: ["Option 16"], text: "" },
    ]);
  });
}

for (const [width, height, maxCardHeight] of [
  [390, 844, 420],
  [1000, 800, 340],
] as const) {
  test(`short permission and question cards keep compact height at ${width}x${height}`, async () => {
    const perm = await openProbe("short-permission", width, height);
    await perm.waitFor("id:permission-request");
    await perm.waitFor("id:answer-allow-once");
    await perm.wait(200);
    const permCard = perm.layout("id:permission-request")!;
    const permScroll = perm.layout("id:permission-request:scroll")!;
    const permDesc = perm.layout("text:Verify formatting and types.")!;
    const permCmd = perm.layout("text:make check")!;
    const permAllow = perm.layout("id:answer-allow-once")!;
    expect(permCard.height).toBeLessThan(maxCardHeight);
    expect(inside(permDesc, permScroll.y, permScroll.y + permScroll.height)).toBe(true);
    expect(inside(permCmd, permScroll.y, permScroll.y + permScroll.height)).toBe(true);
    expect(inside(permAllow, 0, height)).toBe(true);

    const question = await openProbe("short-question", width, height);
    await question.waitFor("id:questions-request");
    await question.waitFor("role:button[Send answers]");
    await question.wait(200);
    const questionCard = question.layout("id:questions-request")!;
    const submit = question.layout("role:button[Send answers]")!;
    expect(questionCard.height).toBeLessThan(maxCardHeight);
    expect(inside(submit, 0, height)).toBe(true);
  });
}

function horizontallyInside(box: { x: number; width: number }, left: number, right: number) {
  return box.x >= left - 1 && box.x + box.width <= right + 1;
}

test("many permission options on a short screen keep body and every option reachable", async () => {
  const app = await openProbe("many-options-permission", 390, 500);
  await app.waitFor("id:permission-request");
  await app.waitFor("id:answer-opt-0");
  await app.wait(250);

  const card = app.layout("id:permission-request")!;
  const vp = app.layout("id:permission-request:card-scroll")!;
  expect(vp.height).toBeGreaterThanOrEqual(40);

  let sawLastNote = false;
  for (let step = 0; step < 30; step++) {
    const last = app.layout("text:Final note: confirm the output above before allowing execution.");
    if (last && inside(last, vp.y, vp.y + vp.height)) {
      sawLastNote = true;
      break;
    }
    await app.scroll("id:permission-request:card-scroll", 220);
    await app.wait(60);
  }
  expect(sawLastNote).toBe(true);

  await app.scroll("id:permission-request:card-scroll", 4000);
  await app.waitUntil(() => {
    const lastOption = app.layout("id:answer-opt-7");
    return Boolean(lastOption && inside(lastOption, 0, 500));
  });
  const lastOption = app.layout("id:answer-opt-7")!;
  expect(horizontallyInside(lastOption, card.x, card.x + card.width)).toBe(true);
  await app.press("id:answer-opt-7");
  await app.waitUntil(() => app.storage().answered === "opt-7");
  expect(app.storage().answered).toBe("opt-7");
});

test("twenty permission options stack vertically inside card width and remain clickable", async () => {
  const app = await openProbe("twenty-options-permission", 390, 420);
  await app.waitFor("id:permission-request");
  await app.waitFor("id:answer-opt-0");
  await app.wait(250);

  const card = app.layout("id:permission-request")!;
  await app.scroll("id:permission-request:card-scroll", 4000);
  await app.waitUntil(() => {
    const lastOption = app.layout("id:answer-opt-19");
    return Boolean(lastOption && inside(lastOption, 0, 420));
  });
  const lastOption = app.layout("id:answer-opt-19")!;
  const prevOption = app.layout("id:answer-opt-18")!;
  expect(prevOption.y + prevOption.height).toBeLessThan(lastOption.y);
  expect(horizontallyInside(lastOption, card.x, card.x + card.width)).toBe(true);
  expect(horizontallyInside(prevOption, card.x, card.x + card.width)).toBe(true);

  await app.press("id:answer-opt-19");
  await app.waitUntil(() => app.storage().answered === "opt-19");
  expect(app.storage().answered).toBe("opt-19");
});

test("guest conversation with a long permission card scrolls and keeps actions clickable", async () => {
  const app = await openProbe("guest-long-permission", 390, 500);
  await app.waitFor("id:permission-request");
  await app.waitFor("id:answer-allow-once");
  await app.wait(250);

  expect(inside(app.layout("id:answer-allow-once")!, 0, 500)).toBe(true);
  await app.scroll("id:permission-request:scroll", 4000);
  await app.waitUntil(() => {
    const last = app.layout("text:LAST_INPUT_LINE");
    const vp = app.layout("id:permission-request:scroll");
    return Boolean(last && vp && inside(last, vp.y, vp.y + vp.height));
  });
  await app.press("id:answer-allow-once");
  await app.waitUntil(() => app.storage().answered === "allow-once");
  expect(app.storage().answered).toBe("allow-once");
});

test("collapsed question card ignores 1 and mod+enter until expanded", async () => {
  const app = await openProbe("short-question", 390, 844);
  await app.waitFor("id:questions-request");
  await app.waitFor("id:question-format-Summary");
  await app.wait(200);

  await app.press("id:questions-request:collapse");
  await app.waitFor("label:Expand");
  await app.keyboard.press("1");
  await app.keyboard.press("mod+enter");
  await app.wait(250);
  expect(app.storage().answered).toBeUndefined();

  await app.press("id:questions-request:collapse");
  await app.waitFor("label:Collapse");
  await app.wait(150);
  await app.keyboard.press("1");
  await app.keyboard.press("mod+enter");
  await app.waitUntil(() => Boolean(app.storage().answered));
  expect(JSON.parse(app.storage().answered)).toEqual([
    { questionId: "format", choices: ["Summary"], text: "" },
  ]);
});

test("four-option permission card stacks every choice vertically inside card width", async () => {
  for (const [width, height] of [
    [390, 844],
    [1000, 800],
  ] as const) {
    const app = await openProbe("four-options-permission", width, height);
    await app.waitFor("id:answer-allow-once");
    await app.wait(200);

    const card = app.layout("id:permission-request")!;
    const primary = app.layout("id:answer-allow-once")!;
    const session = app.layout("id:answer-allow-session")!;
    const project = app.layout("id:answer-allow-project")!;
    const deny = app.layout("id:answer-deny")!;

    expect(primary.y + primary.height).toBeLessThan(session.y);
    expect(session.y + session.height).toBeLessThan(project.y);
    expect(project.y + project.height).toBeLessThan(deny.y);
    for (const box of [primary, session, project, deny]) {
      expect(horizontallyInside(box, card.x, card.x + card.width)).toBe(true);
      expect(Math.abs(box.width - primary.width)).toBeLessThanOrEqual(2);
    }
  }
});

test("long permission option labels wrap vertically without horizontal clipping", async () => {
  const app = await openProbe("long-label-options-permission", 390, 844);
  await app.waitFor("id:answer-allow-remember");
  await app.wait(200);

  const card = app.layout("id:permission-request")!;
  const allowOnce = app.layout("id:answer-allow-once")!;
  const allowRemember = app.layout("id:answer-allow-remember")!;
  const deny = app.layout("id:answer-deny")!;

  expect(allowOnce.y + allowOnce.height).toBeLessThan(allowRemember.y);
  expect(allowRemember.y + allowRemember.height).toBeLessThan(deny.y);
  expect(allowRemember.height).toBeGreaterThan(allowOnce.height);
  for (const box of [allowOnce, allowRemember, deny]) {
    expect(horizontallyInside(box, card.x, card.x + card.width)).toBe(true);
  }
  await app.press("id:answer-allow-remember");
  await app.waitUntil(() => app.storage().answered === "allow-remember");
  expect(app.storage().answered).toBe("allow-remember");
});

for (const [width, height] of [
  [390, 844],
  [1000, 800],
] as const) {
  test(`multi-question progress-to-actions gap stays 16pt at ${width}x${height}`, async () => {
    const app = await openProbe("multi-question", width, height);
    await app.waitFor("role:progressbar");
    await app.waitFor("role:button[Next]");
    await app.wait(200);

    const progress = app.layout("role:progressbar")!;
    const next = app.layout("role:button[Next]")!;
    expect(Math.abs(next.y - (progress.y + progress.height) - 16)).toBeLessThanOrEqual(1.5);
  });
}

test("long question card shows validation error in view without scrolling", async () => {
  const app = await openProbe("long-question", 390, 500);
  await app.waitFor("role:button[Send answers]");
  await app.wait(200);

  await app.press("role:button[Send answers]");
  await app.waitFor("text:Choose an answer to continue.");
  expect(inside(app.layout("text:Choose an answer to continue.")!, 0, 500)).toBe(true);
});

test("long multi-line title card scrolls whole card on short viewport", async () => {
  const app = await openProbe("long-title-permission", 390, 420);
  await app.waitFor("id:permission-request:header");
  await app.wait(250);

  const header = app.layout("id:permission-request:header")!;
  expect(header.height).toBeGreaterThan(100);

  await app.scroll("id:permission-request:card-scroll", 4000);
  await app.waitUntil(() => {
    const allow = app.layout("id:answer-allow-once");
    const deny = app.layout("id:answer-deny");
    return Boolean(allow && deny && inside(allow, 0, 420) && inside(deny, 0, 420));
  });
  await app.press("id:answer-allow-once");
  await app.waitUntil(() => app.storage().answered === "allow-once");
  expect(app.storage().answered).toBe("allow-once");
});

test("multiple long guest permission cards scroll in outer list without crushing composer or actions", async () => {
  const app = await openProbe("guest-many-permissions", 390, 500);
  await app.waitFor("id:guest-requests");
  await app.waitFor("id:answer-allow-1");
  await app.wait(250);

  const composer = app.layout("id:guest-composer-stub")!;
  expect(inside(composer, 0, 500)).toBe(true);
  expect(composer.height).toBeGreaterThanOrEqual(48 - 1);

  // Cards measure as they appear, so the end moves; scrolling past it throws.
  for (let step = 0; step < 6; step++) {
    const button = app.layout("id:answer-allow-3");
    const box = app.layout("id:guest-requests")!;
    if (button && inside(button, box.y, box.y + box.height)) break;
    // A viewport shorter than the stacked buttons cannot show them all at its end.
    const past = button ? button.y + button.height - box.y - box.height : 6000;
    await app.scroll("id:guest-requests", past);
    await app.wait(100);
  }
  await app.waitUntil(() => {
    const allow3 = app.layout("id:answer-allow-3");
    const vp = app.layout("id:guest-requests");
    return Boolean(
      allow3 && vp && inside(allow3, vp.y, vp.y + vp.height) && inside(allow3, 0, 500),
    );
  });
  await app.press("id:answer-allow-3");
  await app.waitUntil(() => app.storage().answered === "allow-3");
  expect(app.storage().answered).toBe("allow-3");
});

test("very short secret card keeps input usable and scrolls to every button", async () => {
  const app = await openProbe("secret-short", 390, 240);
  await app.waitFor("id:secret-request");
  await app.waitFor("id:secret-token");
  await app.wait(250);

  const field = app.layout("id:secret-token")!;
  expect(field.height).toBeGreaterThanOrEqual(32);

  await app.scroll("id:secret-request:card-scroll", 40);
  await app.type("id:secret-token", "sample-token");

  await app.scroll("id:secret-request:card-scroll", 2000);
  await app.waitUntil(() => {
    const save = app.layout("id:secret-save");
    const decline = app.layout("id:secret-decline");
    return Boolean(save && decline && inside(save, 0, 240) && inside(decline, 0, 240));
  });
  await app.press("id:secret-save");
  await app.waitUntil(() => Boolean(app.storage().answered));
  expect(JSON.parse(app.storage().answered)).toEqual({ token: "sample-token" });
});

test("guest question keeps text and focus when a second request arrives and leaves", async () => {
  const app = await openProbe("guest-question-live", 390, 500);
  await app.waitFor("id:questions-request");
  await app.waitFor("id:question-format-other");
  await app.wait(200);

  await app.type("id:question-format-other", "hello");
  expect(app.value("id:question-format-other")).toBe("hello");

  // Add a second request via keymap so focus is not stolen by a test button.
  await app.keyboard.press("mod+shift+2");
  await app.waitFor("id:answer-allow-extra");
  await app.wait(150);
  expect(app.value("id:question-format-other")).toBe("hello");
  await app.keyboard.press("a");
  expect(app.value("id:question-format-other")).toBe("helloa");

  // Remove the second request and verify text and focus still remain intact.
  await app.keyboard.press("mod+shift+1");
  await app.waitUntil(() => app.count("id:answer-allow-extra") === 0);
  await app.wait(150);
  expect(app.value("id:question-format-other")).toBe("helloa");
  await app.keyboard.press("b");
  expect(app.value("id:question-format-other")).toBe("helloab");

  await app.keyboard.press("mod+enter");
  await app.waitUntil(() => Boolean(app.storage().answered));
  expect(JSON.parse(app.storage().answered)).toEqual([
    { questionId: "format", choices: [], text: "helloab" },
  ]);
});

test("guest question keeps focus when a second text-only questionnaire arrives", async () => {
  const app = await openProbe("guest-two-questions-live", 390, 500);
  await app.waitFor("id:questions-request");
  await app.waitFor("id:question-format-other");
  await app.wait(200);

  await app.type("id:question-format-other", "hello");
  expect(app.value("id:question-format-other")).toBe("hello");

  await app.keyboard.press("mod+shift+2");
  await app.waitFor("text:Add a release note");
  await app.wait(150);
  expect(app.count("id:question-note-other")).toBe(1);

  // Typing without targeting any input proves focus stayed on the first question.
  await app.keyboard.press("a");

  await app.keyboard.press("mod+shift+1");
  await app.waitUntil(() => !app.shows("Add a release note"));
  await app.wait(150);
  expect(app.value("id:question-format-other")).toBe("helloa");
  await app.keyboard.press("b");
  expect(app.value("id:question-format-other")).toBe("helloab");
});

test("very short guest window with two requests keeps request scroll usable and buttons clickable", async () => {
  const app = await openProbe("guest-two-permissions", 500, 190);
  await app.waitFor("id:guest-requests");
  await app.waitFor("id:answer-allow-1");
  await app.wait(250);

  const vp = app.layout("id:guest-requests")!;
  const composer = app.layout("id:guest-composer-stub")!;
  expect(vp.height).toBeGreaterThanOrEqual(50);
  expect(inside(composer, 0, 190)).toBe(true);
  expect(composer.height).toBeGreaterThanOrEqual(47);

  // Cards measure as they appear, so the end moves; scrolling past it throws.
  for (let step = 0; step < 6; step++) {
    const button = app.layout("id:answer-allow-2");
    const box = app.layout("id:guest-requests")!;
    if (button && inside(button, box.y, box.y + box.height)) break;
    // A viewport shorter than the stacked buttons cannot show them all at its end.
    const past = button ? button.y + button.height - box.y - box.height : 6000;
    await app.scroll("id:guest-requests", past);
    await app.wait(100);
  }
  await app.waitUntil(() => {
    const allow2 = app.layout("id:answer-allow-2");
    const box = app.layout("id:guest-requests");
    return Boolean(
      allow2 && box && inside(allow2, box.y, box.y + box.height) && inside(allow2, 0, 190),
    );
  });
  await app.press("id:answer-allow-2");
  await app.waitUntil(() => app.storage().answered === "allow-2");
  expect(app.storage().answered).toBe("allow-2");
});

test("a single guest card grows back after a tiny window, and going offline shows why", async () => {
  const app = await openProbe("guest-long-permission", 500, 420);
  await app.waitFor("id:guest-requests");
  await app.wait(250);
  const before = app.layout("id:guest-requests")!.height;

  await app.keyboard.press("mod+shift+3");
  await app.wait(250);
  expect(app.layout("id:guest-requests")!.height).toBeLessThan(before);
  await app.keyboard.press("mod+shift+4");
  await app.waitUntil(() => app.layout("id:guest-requests")!.height >= before - 1);

  // The dock is gone once offline, so its room belongs to the explanation.
  await app.keyboard.press("mod+shift+5");
  await app.waitUntil(() => app.count("id:guest-requests") === 0);
  await app.wait(250);
  const why = app.layout("id:guest-offline")!;
  expect(why.height).toBeGreaterThan(10);
  expect(why.y + why.height).toBeLessThanOrEqual(
    app.layout("id:guest-top")!.y + app.layout("id:guest-top")!.height + 1,
  );
});
