import { expect, open, test } from "nsh/test";

const editor = "id:message:editor";
const send = "role:button[Send]";
const machine = "id:machine-picker";
const project = "id:draft-project";
const checkout = "id:draft-checkout";
const search = "label:Search projects or type a path";
const own = "role:button[Use the project's own directory]";
type App = Awaited<ReturnType<typeof open>>;

async function draft(storage: Record<string, string> = {}) {
  const app = await open("./DraftPlaceProbe.tsx", {
    platform: "macos",
    width: 1400,
    height: 900,
    storage,
  });
  await app.keyboard.press("mod+n");
  await app.waitFor(project);
  return app;
}

async function choose(app: App, path: string) {
  await app.press(project);
  await app.waitFor(search);
  await app.press(path);
  await app.waitFor(search, { state: "gone" });
}

async function switchTo(app: App, node: string) {
  await app.press(machine);
  await app.press(`role:option[${node}]`);
  await app.waitUntil(() => app.storage().switched === node);
  await app.waitFor(`role:button[Machine: ${node}]`);
  await app.waitFor("Changing the machine…", { state: "gone" });
}

async function submit(app: App, node: string, path: string) {
  await app.waitUntil(() => app.enabled(send));
  await app.press(send);
  await app.waitUntil(() => !!app.storage().sent);
  expect(app.storage().created).toBe(JSON.stringify({ node, path }));
}

test("desktop keeps each machine's project and a single draft across switches", async () => {
  const app = await draft();
  await app.type(editor, "Keep this message");
  await app.press(machine);
  await app.waitFor("away");
  // A disabled option may ignore the press or the host may reject it.
  await app.press("away").catch(() => {});
  await app.keyboard.press("escape");
  await app.waitFor("role:button[Machine: laptop]");
  expect(app.storage().switched).toBeUndefined();
  await choose(app, "/laptop/app");
  await app.waitFor(checkout);
  await switchTo(app, "server");
  await choose(app, "/server/api");
  await switchTo(app, "laptop");
  await app.waitFor("role:button[Project: app]");
  await switchTo(app, "server");
  await app.waitFor("role:button[Project: api]");
  await app.waitFor(checkout);
  await submit(app, "server", "/server/api");
  expect(app.storage().sent).toBe("Keep this message");
});

function expectServerDefaults(app: App) {
  expect(JSON.parse(app.storage().requested)).toEqual({
    permission: "ask",
    model: "",
    provider: "",
  });
}

for (const source of ["default", "synthetic-provider"]) {
  test(`an empty machine creates with its own defaults after leaving ${source}`, async () => {
    const app = await draft({ "synthetic-source": source });
    await switchTo(app, "server");
    await app.type(editor, "Synthetic first message");
    await submit(app, "server", "");
    expectServerDefaults(app);
  });
}

test("a failed desktop switch keeps the selected directory", async () => {
  const app = await draft({ "fail-switch": "yes" });
  await choose(app, "/laptop/site");
  await app.press(machine);
  await app.press("server");
  await app.waitFor("Error: Synthetic switch failure");
  expect(app.count(checkout)).toBe(0);
  await app.type(editor, "Stay here");
  await submit(app, "laptop", "/laptop/site");
});

test("projects with the same name show the distinguishing parent", async () => {
  const app = await draft();
  await switchTo(app, "server");
  await choose(app, "/server/two/tools");
  await app.waitFor("role:button[Project: tools · two]");
});

for (const interrupted of [false, true]) {
  const change = interrupted ? "interrupted" : "external";
  test(`an ${change} machine change drops the previous directory`, async () => {
    const app = await draft(interrupted ? { "interrupt-switch": "yes" } : {});
    await choose(app, "/laptop/app");
    await app.waitFor(checkout);
    await app.type(editor, "Keep the text");
    if (interrupted) await switchTo(app, "server");
    else await app.keyboard.press("mod+shift+5");
    await app.waitFor("role:button[Machine: server]");
    await app.waitFor("role:button[Project: No project]");
    expect(app.count(checkout)).toBe(0);
    await submit(app, "server", "");
    expect(app.storage().sent).toBe("Keep the text");
  });
}

test("switching from none preserves the next machine's saved project for later", async () => {
  const app = await draft();
  await choose(app, "/laptop/app");
  await switchTo(app, "server");
  await choose(app, "/server/api");
  await choose(app, "No project");
  await switchTo(app, "laptop");
  await app.waitFor("role:button[Project: No project]");
  await switchTo(app, "server");
  await choose(app, "/server/api");
  await switchTo(app, "laptop");
  await app.waitFor(checkout);
  await app.type(editor, "Back to the saved project");
  await submit(app, "laptop", "/laptop/app");
});

test("a desktop project search can add a history folder and then choose none", async () => {
  const app = await draft();
  await app.press(project);
  await app.type(search, "notes");
  await app.press("/laptop/notes");
  await app.waitUntil(() => app.storage().added === "laptop:/laptop/notes");
  await app.waitFor(checkout);
  await choose(app, "No project");
  await switchTo(app, "server");
  await switchTo(app, "laptop");
  await app.type(editor, "Outside a project");
  await submit(app, "laptop", "");
});

test("a failed history project on another machine returns to its usable home", async () => {
  const app = await draft({ "fail-project": "yes" });
  await switchTo(app, "server");
  const openProject = async (name: string) => {
    await app.keyboard.press("mod+k");
    await app.waitFor("id:workspace-search");
    await app.type("label:Search projects and conversations, or type a path", name);
    await app.keyboard.press("enter");
  };
  await openProject("api");
  await app.waitFor("id:project-search");
  await openProject("notes");
  await app.waitFor("Synthetic project failure");
  expect(app.storage().switched).toBe("laptop");
  expect(app.storage().added).toBe("laptop:/laptop/notes");
  expect(app.count("id:project-search")).toBe(0);
  await app.waitFor(editor);
  await app.type(editor, "From the new home");
  await submit(app, "laptop", "");
  expect(app.storage().sent).toBe("From the new home");
});

test("an external machine switch from project details leaves a usable home composer", async () => {
  const app = await draft({ "synthetic-source": "default" });
  await app.keyboard.press("mod+k");
  await app.waitFor("id:workspace-search");
  await app.type("label:Search projects and conversations, or type a path", "site");
  await app.keyboard.press("enter");
  await app.waitFor("id:project-search");
  await app.keyboard.press("mod+shift+5");
  await app.waitFor("id:project-search", { state: "gone" });
  await app.waitFor(editor);
  await app.type(editor, "Synthetic home message");
  await submit(app, "server", "");
  expectServerDefaults(app);
});

test("browsing starts at the typed path and selects the added folder", async () => {
  const app = await draft();
  await app.press(project);
  await app.type(search, "  /laptop  ");
  await app.press("role:button[Browse folders…]");
  await app.waitFor("extra");
  expect(app.storage()["browse-start"]).toBe("/laptop");
  await app.press("extra");
  await app.press("role:button[Choose]");
  await app.waitFor(checkout);
  await app.type(editor, "Added folder");
  await submit(app, "laptop", "/laptop/extra");
});

async function openWorktree(app: App, path: string) {
  await choose(app, path);
  await app.waitFor(checkout);
  await app.press(checkout);
  await app.press("role:button[Checkout]");
  await app.press("New worktree");
}

async function newWorktree(app: App, path = "/laptop/app") {
  await openWorktree(app, path);
  await app.type("label:Branch name", "try-this");
  await app.press("role:button[from]");
  await app.press("release");
  await app.press("role:button[Save]");
  await app.type(editor, "Synthetic message");
}

for (const resolved of [true, false]) {
  const timing = resolved ? "after the folder resolves" : "before the folder resolves";
  test(`a history folder reuses its own conversation ${timing}`, async () => {
    const app = await draft({
      "hold-project": "yes",
      "reject-message": "yes",
      "creation-cwd": resolved ? "/laptop/notes" : "/laptop/real",
    });
    await choose(app, "/laptop/notes");
    await app.waitUntil(() => app.storage().resolving === "waiting");
    await app.waitFor("role:button[Checkout: feature/open]");
    await app.type(editor, "Retry in this folder");
    await app.press(send);
    await app.waitFor("Error: Synthetic delivery failure");
    expect(app.storage()["sent-origin"]).toBe("laptop/made-1");
    if (resolved) {
      await app.keyboard.press("mod+shift+7");
      await app.waitFor("role:button[Project: real]");
      await app.waitFor("role:button[Checkout: feature/open]");
    } else await app.waitFor("role:button[Project: notes]");
    await app.waitFor("id:made-place");
    await submit(app, "laptop", "/laptop/notes");
    expect(app.storage()["conversations-made"]).toBe("1");
    expect(app.storage()["sent-to"]).toBe("made-1");
    expect(app.storage().sent).toBe("Retry in this folder");
    if (!resolved) await app.keyboard.press("mod+shift+7");
  });
}

test("a rejected branch keeps its draft and error across folder resolution and retry", async () => {
  const app = await draft({ "hold-project": "yes", "competing-checkout": "yes" });
  await newWorktree(app, "/laptop/notes");
  await app.waitUntil(() => app.storage().resolving === "waiting");
  await app.press(send);
  const refused = () => app.texts().some((text) => text.includes("Synthetic branch conflict"));
  await app.waitUntil(refused);
  await app.keyboard.press("mod+shift+7");
  await app.waitFor("role:button[Project: real]");
  await app.waitUntil(() => app.enabled(send));
  await app.waitUntil(refused);
  await app.press(send);
  await app.waitUntil(() => app.texts().some((text) => text.includes("try-this already exists")));
  expect(app.storage().created).toBeUndefined();
  expect(app.storage().sent).toBeUndefined();
  expect(await app.value(editor)).toBe("Synthetic message");
});

test("a resolved history folder retains its checkout and prepared conversation", async () => {
  const app = await draft({ "hold-project": "yes", "reject-message": "yes" });
  await newWorktree(app, "/laptop/notes");
  await app.waitUntil(() => app.storage().resolving === "waiting");
  await app.press(send);
  await app.waitFor("Error: Synthetic delivery failure");
  await app.keyboard.press("mod+shift+7");
  await app.waitFor("role:button[Project: real]");
  await app.waitFor("role:button[Checkout: try-this]");
  await app.waitFor("id:made-place");
  await app.waitFor("Error: Synthetic delivery failure");
  await submit(app, "laptop", "/worktrees/try-this");
  expect(JSON.parse(app.storage().worktree).from).toBe("release");
  expect(app.storage()["worktrees-made"]).toBe("1");
  expect(app.storage()["conversations-made"]).toBe("1");
});

test("a resolved alias keeps the real project's worktree and conversation together", async () => {
  const app = await draft({
    "hold-project": "yes",
    "resolve-to": "/laptop/app",
    "reject-message": "yes",
    "reject-second": "yes",
  });
  await openWorktree(app, "/laptop/app");
  await app.press("role:button[Save]");
  await app.type(editor, "Retry in the displayed checkout");
  await app.press(send);
  await app.waitFor("Error: Synthetic delivery failure");
  const first = JSON.parse(app.storage().worktree);
  expect(first.from).toBe("main");
  expect(app.storage()["sent-origin"]).toBe("laptop/made-1");

  await openWorktree(app, "/laptop/notes");
  await app.press("role:button[Save]");
  await app.waitUntil(() => app.storage().resolving === "waiting");
  await app.press(send);
  await app.waitFor("Error: Synthetic creation failure");
  const second = JSON.parse(app.storage().worktree);
  expect(second.path).toBe("/laptop/notes");
  expect(second.from).toBe("main");
  expect(second.branch === first.branch).toBe(false);
  await app.waitFor(`role:button[Checkout: ${second.branch}]`);
  expect(app.storage().sent).toBeUndefined();

  await app.keyboard.press("mod+shift+7");
  await app.waitFor("role:button[Project: app]");
  await app.waitFor(`role:button[Checkout: ${first.branch}]`);
  await app.waitFor("id:made-place");
  await submit(app, "laptop", `/worktrees/${first.branch}`);
  expect(app.storage()["sent-to"]).toBe("made-1");
  expect(app.storage().sent).toBe("Retry in the displayed checkout");
  expect(app.storage()["worktrees-made"]).toBe("2");
  expect(app.storage()["conversations-made"]).toBe("1");
});

test("a saved branch follows a history folder to its real path before creation", async () => {
  const app = await draft({ "hold-project": "yes" });
  await newWorktree(app, "/laptop/notes");
  await app.waitUntil(() => app.storage().resolving === "waiting");
  await app.keyboard.press("mod+shift+7");
  await app.waitFor("role:button[Project: real]");
  await app.waitFor("role:button[Checkout: try-this]");
  await submit(app, "laptop", "/worktrees/try-this");
  expect(JSON.parse(app.storage().worktree)).toEqual({
    path: "/laptop/real",
    branch: "try-this",
    from: "release",
  });
});

test("a subfolder only trusts an ancestor checkout in a complete list", async () => {
  const path = "/linked/feature/src";
  for (const partial of [false, true]) {
    const app = await draft(partial ? { "partial-list": "yes" } : {});
    await choose(app, path);
    await app.waitFor(`role:button[Checkout: ${partial ? path : "feature"}]`);
    await app.press(checkout);
    await app.press("role:button[Save]");
    await app.type(editor, "Use this subfolder");
    await submit(app, "laptop", path);
  }
});

test("desktop uses the selected base and checks an uncertain creation before sending", async () => {
  const app = await draft({ "unknown-creation": "yes" });
  await newWorktree(app);
  await app.press(send);
  await app.waitFor("Check creation outcome");
  expect(app.storage().sent).toBeUndefined();
  await app.press("Check creation outcome");
  await app.waitFor("id:made-place");
  await submit(app, "laptop", "/worktrees/try-this");
  expect(app.storage().worktree).toBe(
    '{"path":"/laptop/app","branch":"try-this","from":"release"}',
  );
  expect(app.storage()["worktrees-made"]).toBe("1");
  expect(app.storage()["conversations-made"]).toBe("1");
});

test("desktop keeps the draft when a recovered worktree is missing files", async () => {
  const app = await draft({ "lose-answer": "yes", "cut-short": "yes" });
  await newWorktree(app);
  await app.press(send);
  await app.waitUntil(() => app.storage()["cut-short"] === "done");
  await app.waitFor("id:send-blocked", { state: "gone" });
  expect(app.storage().sent).toBeUndefined();
  expect(await app.value(editor)).toBe("Synthetic message");
});

test("a desktop draft stays editable until its checkout is known", async () => {
  const app = await draft({ "hold-list": "yes" });
  await app.press("role:button[New conversation in app]");
  await app.waitUntil(() => app.storage().listing === "waiting");
  await app.type(editor, "Keep typing");
  await app.keyboard.press("enter");
  expect(await app.value(editor)).toBe("Keep typing");
  expect(app.enabled(send)).toBe(false);
  expect(app.storage().created).toBeUndefined();
  await app.keyboard.press("mod+shift+4");
  await app.waitFor(checkout);
  await submit(app, "laptop", "/laptop/app");
  expect(app.storage().sent).toBe("Keep typing");
});

test("a pending image selection follows the draft when its checkout arrives", async () => {
  const app = await draft({ "hold-list": "yes", "slow-history": "yes" });
  await choose(app, "/laptop/app");
  await app.waitUntil(() => app.storage().listing === "waiting");
  await app.type(editor, "With an image");
  await app.press("label:Attach files");
  await app.waitUntil(() => app.storage().picking === "waiting");
  await app.keyboard.press("mod+shift+4");
  await app.waitFor(checkout);
  await app.waitFor(own, { state: "gone" });
  await app.waitFor("Adding files…");
  expect(app.enabled(send)).toBe(false);
  await app.keyboard.press("mod+shift+6");
  await app.waitFor("Adding files…", { state: "gone" });
  await app.press(send);
  await app.waitUntil(() => !!app.storage().sent);
  expect(app.storage()["sent-files"]).toBe("1");
  expect(app.storage()["worktrees-made"]).toBe("1");
});

test("late history supplies a new worktree and a taken name is replaced", async () => {
  const app = await draft({ "slow-history": "yes", "branch-alone": "yes" });
  await choose(app, "/laptop/app");
  await app.waitUntil(() => app.storage()["slow-history"] === "done");
  await app.type(editor, "Start from main");
  await app.waitFor(checkout);
  await app.waitFor(own, { state: "gone" });
  expect(app.count("role:button[Checkout: feature/open]")).toBe(0);
  await app.press(send);
  await app.waitUntil(() => !!app.storage().sent);
  expect(!!app.storage().worktree).toBe(true);
  const worktree = JSON.parse(app.storage().worktree);
  expect(worktree.from).toBe("main");
  expect(app.storage()["branch-alone"]).toBe("done");
  expect(app.storage()["worktrees-made"]).toBe("1");
  expect(app.storage().created).toBe(
    JSON.stringify({ node: "laptop", path: `/worktrees/${worktree.branch}` }),
  );
});

test("an incomplete recovery keeps the generated branch for the next send", async () => {
  const app = await draft({ "lose-answer": "yes", "partial-recovery": "yes" });
  await openWorktree(app, "/laptop/app");
  await app.press("role:button[Save]");
  await app.type(editor, "Try once");
  await app.press(send);
  await app.waitUntil(() => app.storage()["partial-recovery"] === "done");
  await app.waitFor("id:send-blocked", { state: "gone" });
  const { branch } = JSON.parse(app.storage().worktree);
  expect(app.storage().sent).toBeUndefined();
  await app.waitFor(`role:button[Checkout: ${branch}]`);
  await submit(app, "laptop", `/worktrees/${branch}`);
  expect(app.storage()["worktrees-made"]).toBe("1");
});

test("failed desktop listings allow retry or an explicit project directory", async () => {
  for (const retry of [true, false]) {
    const app = await draft({ "fail-list": "yes", "partial-list": "yes" });
    await choose(app, "/laptop/app");
    await app.waitFor("role:button[Try again]");
    if (retry) {
      await app.press("role:button[Try again]");
      await app.waitFor("Some checkouts could not be listed.");
      await app.waitFor("role:button[Checkout: feature/open]");
    } else await app.press(own);
    await app.type(editor, "Use the project");
    await submit(app, "laptop", "/laptop/app");
  }
});
