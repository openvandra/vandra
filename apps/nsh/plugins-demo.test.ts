import { expect, open, test } from "nsh/test";

test("390-point plugin settings fit seven digits and align resets in both languages", async () => {
  const app = await open("./PluginsDemo.tsx", { platform: "macos", width: 390, height: 844 });
  await app.waitFor("id:plugin-row:auto-compact");
  expect(app.layout("id:plugins-demo")?.width).toBe(390);
  const input = "id:plugin-field:compactThreshold";
  const restore = "id:plugin-restore:compactThreshold";
  const advanced = "id:plugin-advanced";

  for (const scene of ["detail", "detail-zh"]) {
    const chinese = scene === "detail-zh";
    await app.press(`id:demo-scene:${scene}`);
    const resetLabel = chinese ? "恢复默认" : "Reset to default";
    await app.waitFor(resetLabel);
    await app.waitFor(input);
    if (!chinese) {
      await app.type(input, "");
      await app.keyboard.press("mod+a");
      await app.keyboard.press("backspace");
      await app.type(input, "1000000");
    }
    expect(await app.value(input)).toBe("1000000");
    expect(app.shows(input)).toBe(true);
    const box = app.layout(input)!;
    const reset = app.layout(restore)!;
    const unit = app.layout("text:tokens")!;
    expect(box.width >= 240 && box.height > 0).toBe(true);
    expect(box.clipped).toBe(false);
    expect(unit.clipped).toBe(false);
    expect(unit.x >= box.x + box.width && unit.x + unit.width <= 390).toBe(true);
    expect(reset.y >= box.y + box.height).toBe(true);
    expect(Math.abs(reset.x - box.x) <= 1).toBe(true);
    expect(Math.abs(app.layout(`text:${resetLabel}`)!.x - box.x) <= 1).toBe(true);
    expect(reset.x + reset.width <= 390).toBe(true);
    const labels = chinese
      ? ["压缩阈值", "本机设置", "恢复默认", "高级", "设为 0 可关闭自动压缩。"]
      : [
          "Compact at",
          "Machine setting",
          "Reset to default",
          "Advanced",
          "Set to zero to turn off automatic compaction.",
        ];
    for (const label of labels) {
      const text = app.layout(`text:${label}`)!;
      expect(text.clipped).toBe(false);
      expect(text.width > 0 && text.x >= 0 && text.x + text.width <= 390).toBe(true);
    }
    expect(app.count("id:plugin-scope-node")).toBe(0);
    expect(app.layout(advanced)!.width >= 330).toBe(true);
    expect(app.accessibility(advanced)?.expanded).toBe(false);
    await app.press(advanced);
    await app.waitUntil(() => app.layout("id:plugin-field:compactPriority")?.clipped === false);
    expect(app.accessibility(advanced)?.expanded).toBe(true);
    if (chinese) {
      const toggle = app.layout("id:plugin-field:compactPriority")!;
      const priorityReset = app.layout("id:plugin-restore:compactPriority")!;
      expect(Math.abs(priorityReset.x - toggle.x) <= 1).toBe(true);
    }
    await app.press(advanced);
    expect(app.accessibility(advanced)?.expanded).toBe(false);
  }
});

test("plugins demo covers all states at desktop and phone widths", async () => {
  for (const [width, height] of [
    [960, 760],
    [390, 844],
  ] as const) {
    const app = await open("./PluginsDemo.tsx", { platform: "macos", width, height });
    await app.waitUntil(() => app.storage()["plugins-demo-ready"] === "true");

    // List view with grouped plugins and custom-path agent.
    await app.waitFor("id:plugin-row:auto-compact");
    await app.waitFor("id:plugin-row:claude");
    await app.waitFor("id:plugin-custom-agent:local-helper");

    // Detail view: automatic compaction machine default + session override.
    await app.press("id:plugin-row:auto-compact");
    await app.waitFor("id:plugin-field:compactThreshold");
    await app.press("id:plugin-session-override:sess-alpha");
    await app.waitUntil(() => app.storage()["plugins-demo-session"] === "sess-alpha");
    await app.waitFor("id:plugin-scope-node");
    await app.press("id:plugin-restore:compactThreshold");
    await app.press("id:plugin-save");
    await app.waitUntil(() => !!app.storage()["plugins-demo-saved"]);
    expect(JSON.parse(app.storage()["plugins-demo-saved"]).input.unset).toEqual([
      "compactThreshold",
    ]);

    // Full declaration sample: enum, visibleWhen, provider/model, secret presence.
    await app.press("id:demo-scene:sample");
    await app.waitFor("id:plugin-field:mode");
    expect(app.count("id:plugin-field:note")).toBe(0);
    await app.press("id:plugin-advanced");
    await app.waitFor("id:plugin-field:provider");
    await app.waitFor("id:plugin-field:model");
    await app.waitFor("Set");
    await app.waitFor("This setting can't be changed here yet.");
    expect(app.count("id:plugin-field:apiKey")).toBe(0);

    // Saving state with Stop waiting.
    await app.press("id:demo-scene:saving");
    await app.waitFor("id:plugin-stop-waiting");
    await app.press("id:plugin-stop-waiting");
    await app.waitUntil(() => app.storage()["plugins-demo-stopped"] === "true");
    await app.waitFor("id:plugin-check-outcome");
    expect(app.count("id:plugin-reviewed")).toBe(0);
    await app.press("id:plugin-check-outcome");
    await app.waitFor("id:plugin-reviewed");
    await app.press("id:plugin-reviewed");
    await app.waitUntil(() => app.count("id:plugin-check-outcome") === 0);

    // Conflict state with reload/keep actions.
    await app.press("id:demo-scene:conflict");
    await app.press("id:plugin-restore:compactThreshold");
    await app.press("id:plugin-save");
    await app.waitFor("id:plugin-conflict-reload");
    const edits = app.texts().filter((text) => text.includes("Your edit:"));
    expect(edits.length).toBe(1);
    expect(edits.join("\n")).toContain("Your edit: Reset to default");
    await app.press("id:plugin-conflict-reload");
    await app.waitUntil(() => app.storage()["plugins-demo-reloaded"] === "true");

    // Failure state preserves field and displays error.
    await app.press("id:demo-scene:failure");
    await app.waitFor("id:plugin-field:compactThreshold");
    await app.waitFor("invalid setting: compactThreshold must be 0 to 1000000 tokens");

    // No-permission read-only state hides save button and shows reason.
    await app.press("id:demo-scene:no-permission");
    await app.waitFor("Managing this Node is required.");
    expect(app.count("id:plugin-save")).toBe(0);

    // Legacy Node state shows update prompt and action.
    await app.press("id:demo-scene:legacy-node");
    await app.waitFor("id:plugins-needs-update");
    await app.press("id:plugins-open-updates");
    await app.waitUntil(() => app.storage()["plugins-demo-updates"] === "true");
  }
});

test("cached session drafts survive switching and a machine refresh shows differences", async () => {
  const app = await open("./PluginsDemo.tsx", { platform: "macos", width: 390, height: 844 });
  const input = "id:plugin-field:compactThreshold";
  const edit = async (value: string) => {
    await app.type(input, "");
    await app.keyboard.press("mod+a");
    await app.keyboard.press("backspace");
    await app.type(input, value);
    expect(await app.value(input)).toBe(value);
  };
  await app.waitFor("id:plugin-row:auto-compact");
  await app.press("id:plugin-row:auto-compact");
  await app.waitFor(input);
  await edit("111111");
  await app.press("id:plugin-session-override:sess-alpha");
  await app.waitFor("id:plugin-scope-node");
  expect(await app.value(input)).toBe("180000");
  await edit("222222");
  await app.press("id:plugin-session-override:sess-beta");
  await app.waitUntil(() => app.storage()["plugins-demo-session"] === "sess-beta");
  expect(await app.value(input)).toBe("150000");
  await edit("333333");
  await app.press("id:plugin-session-override:sess-alpha");
  await app.waitUntil(() => app.storage()["plugins-demo-session"] === "sess-alpha");
  expect(await app.value(input)).toBe("222222");
  await app.press("id:plugin-scope-node");
  await app.waitUntil(() => app.storage()["plugins-demo-session"] === "node");
  expect(await app.value(input)).toBe("111111");
  await app.press("id:plugin-detail-refresh");
  await app.waitFor("id:plugin-conflict-reload");
  expect(app.texts().join(" ")).toContain("Your edit: 111111");
  expect(app.texts().join(" ")).toContain("Current on machine: 190000");
  await app.press("id:plugin-conflict-reload");
  expect(await app.value(input)).toBe("190000");
  await app.press("id:demo-scene:no-permission");
  await app.waitFor("Expired");
  await app.waitFor("Use the command line to grant permissions.");
  expect(app.count("id:plugin-grant:compact.policy")).toBe(0);
  expect(app.count("id:plugin-revoke:compact.policy")).toBe(0);
});

test("a secondary machine shows unknown status and excludes active machine settings", async () => {
  const app = await open("./PluginsTargetProbe.tsx", {
    platform: "macos",
    width: 390,
    height: 844,
  });
  await app.waitFor("id:plugin-row:claude");
  for (const id of ["claude", "password", "oidc"]) {
    expect(app.accessibility(`id:plugin-status:${id}`)?.name).toBe("Status unknown");
  }
  for (const id of ["claude", "password", "oidc", "sticky"]) {
    await app.press(`id:plugin-row:${id}`);
    await app.waitFor("Switch to this machine first to open its settings.");
    if (id !== "sticky") await app.waitFor("Status unknown");
    for (const label of [
      "Not installed",
      "Not configured",
      "Own configuration",
      "Open Machine",
      "Open Providers",
      "Child defaults",
      "Open Joining settings",
    ]) {
      expect(app.texts().includes(label)).toBe(false);
    }
    await app.press("id:probe-list");
    await app.waitFor("id:plugin-row:claude");
  }
});

test("checking an outcome skips the connection of a machine marked offline", async () => {
  const app = await open("./PluginsTargetProbe.tsx", {
    platform: "macos",
    width: 390,
    height: 844,
  });
  await app.waitFor("id:plugin-row:sticky");
  await app.press("id:plugin-row:sticky");
  await app.waitFor("id:plugin-check:restart");
  await app.press("id:plugin-check:restart");
  await app.waitUntil(() => app.texts().join(" ").includes("Could not reach the Node"));
  expect(app.count("id:plugin-reviewed")).toBe(0);
});
