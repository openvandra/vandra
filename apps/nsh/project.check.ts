import { expect, open, test } from "nsh/test";

const capture = false;
test("project worktrees, scratch placement and removal follow the synthetic Node", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 900,
  });
  const state = () => JSON.parse(app.storage().client);
  const project = () => JSON.parse(app.storage()["project-settings"]);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.keyboard.press("mod+shift+8");
  await app.waitUntil(
    () => !!state().selected && state().sessions.length === 1 && !!state().sessions[0].cwd,
  );
  await app.type("id:message:editor", "say Synthetic project reply");
  await app.press("id:message:submit");
  await app.waitUntil(() =>
    state().items.some((entry: { text: string }) => entry.text === "Synthetic project reply"),
  );
  const root = state().sessions[0].cwd;
  // The search palette opens a project's page as well as the sidebar does.
  await app.keyboard.press("mod+k");
  await app.type("label:Search projects and conversations, or type a path", "synthetic-project");
  await app.keyboard.press("enter");
  await app.waitUntil(() => project().worktrees?.checkouts.length === 1 && state().usageReady);
  // The project's search asks the Node what was said in it, too.
  await app.type("id:project-search", "project reply");
  await app.waitFor("text:Mentions", { timeout: 10000 });
  await app.clear("id:project-search");
  await app.press("label:Checkout: main");
  await app.press("role:option[New worktree]");
  await app.type("label:Branch name", "synthetic-branch");
  if (capture) await app.screenshot(".nsh/project-worktree.png");
  await app.type("id:message:editor", "say Synthetic inline project reply");
  if (capture) await app.screenshot(".nsh/project-inline-composer.png");
  await app.press("id:message:submit");
  await app.waitUntil(() =>
    state().items.some(
      (entry: { text: string }) => entry.text === "Synthetic inline project reply",
    ),
  );
  await app.waitUntil(
    () =>
      state().sessions.length === 2 &&
      state().sessions.some((entry: { cwd: string }) => entry.cwd !== root),
  );
  expect(
    state().sessions.some((entry: { cwd: string }) => entry.cwd.endsWith("synthetic-project")),
  ).toBe(true);
  await app.press(`id:sidebar-row:${root} >> role:button[synthetic-project]`);
  await app.press("label:More for synthetic-project");
  await app.press("role:menuitem[Open project]");
  await app.waitUntil(() => project().worktrees?.checkouts.length === 2);
  expect(
    state().sessions.every((entry: { cwd: string }) =>
      project().worktrees.checkouts.some(
        (checkout: { path: string }) => checkout.path === entry.cwd,
      ),
    ),
  ).toBe(true);
  await app.press(`label:Folder of conversations without a project: ${project().scratch}`);
  const scratch = root.replace(/synthetic-project$/, "synthetic-scratch");
  await app.type("id:scratch-path", " ");
  await app.keyboard.press("mod+a");
  await app.paste("id:scratch-path", { text: scratch });
  await app.keyboard.press("mod+shift+u");
  await app.press("role:button[Save]");
  await app.waitUntil(
    () => project().scratch === scratch && project().commands.scratch?.phase === "uncertain",
  );
  await app.press("role:button[Check again]");
  await app.waitUntil(() => project().commands.scratch?.phase === "accepted");
  await app.press("role:button[Remove from sidebar]");
  await app.waitUntil(() =>
    state().projects.some(
      (entry: { path: string; hidden: boolean }) => entry.path === root && entry.hidden,
    ),
  );
  await app.keyboard.press("mod+shift+u");
  await app.press("Synthetic past conversation");
  await app.waitUntil(() =>
    (Object.values(project().commands) as { operation: string; phase: string }[]).some(
      (command) => command.operation === "open" && command.phase === "uncertain",
    ),
  );
  await app.press("role:button[Check unknown project outcome]");
  await app.waitUntil(() =>
    state().items.some((entry: { text: string }) => entry.text === "Synthetic past reply"),
  );
  expect(state().sessions.length).toBe(3);
  if (capture) await app.screenshot(".nsh/project-past.png");
  const original = state().selected;
  await app.press("label:Back");
  await app.press("role:button[Fork]");
  await app.waitUntil(() => state().selected !== original && state().sessions.length === 4);
  await app.waitUntil(() =>
    state().items.some((entry: { text: string }) => entry.text === "Synthetic past reply"),
  );
}, 60000);
