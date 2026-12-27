import { expect, open, test } from "nsh/test";

type App = Awaited<ReturnType<typeof open>>;

// An iPhone Duo's outer screen.
const outer = { platform: "ios" as const, width: 466, height: 678 };
const editor = "id:message:editor";
const drafts = (app: App) => String(app.storage()["native-drafts:synthetic"] ?? "");

async function startNew(app: App) {
  await app.press("label:Toggle Sidebar");
  await app.press("role:button[New conversation]");
  await app.waitFor("New conversation");
}
async function openRow(app: App, title: string) {
  await app.press("label:Toggle Sidebar");
  await app.press(title);
  await app.waitFor("label:Conversation actions");
}
// option presses a row of the composer's options, on the screen with room for a finger.
async function option(app: App, label: string) {
  await app.press("label:Options");
  await app.waitFor(label);
  await app.waitUntil(() => {
    const at = app.layout(label);
    return !!at && at.x >= 0 && at.x + at.width <= 466 && at.y + at.height <= 678;
  });
  await app.press(label);
}
async function sent(app: App) {
  await app.press("role:button[Send]");
  await app.waitUntil(() => !!app.storage().sent);
}

test("a phone starts a conversation on another machine, in a project there", async () => {
  const app = await open("./DraftPlaceProbe.tsx", outer);
  await startNew(app);
  await app.type(editor, "Synthetic message");
  // What an agent may do on one machine is not given to it on another.
  await option(app, "Permissions");
  await app.press("Full access");
  await option(app, "Machine");
  await app.press("server");
  await option(app, "Project");
  await app.press("api");
  await sent(app);
  expect(app.storage().permission).toBe("ask");
  expect(app.storage().sent).toBe("Synthetic message");
  expect(app.storage().created).toBe('{"node":"server","path":"/server/api"}');
});

test("a phone starts in the project's own checkout, or in none outside a repository", async () => {
  const app = await open("./DraftPlaceProbe.tsx", outer);
  await startNew(app);
  await option(app, "Project");
  await app.press("site");
  await app.press("label:Options");
  await app.waitFor("Project");
  expect(app.count("Checkout")).toBe(0);
  await app.press("Project");
  await app.press("app");
  await app.press("label:Options");
  await app.waitFor("role:button[Checkout: feature/open]");
  await app.keyboard.press("escape");
  await app.type(editor, "Synthetic message");
  await sent(app);
  expect(app.storage().created).toBe('{"node":"laptop","path":"/laptop/app"}');
  expect(app.storage().worktree).toBe(undefined);
});

test("a phone starts in a new worktree, made once though the first attempt fails", async () => {
  const app = await open("./DraftPlaceProbe.tsx", { ...outer, storage: { "reject-once": "yes" } });
  await startNew(app);
  await option(app, "Project");
  await app.press("app");
  await option(app, "Checkout");
  await app.press("role:button[Checkout]");
  await app.press("New worktree");
  await app.type("label:Branch name", "try-this");
  await app.press("role:button[Save]");
  await app.type(editor, "Synthetic message");
  await app.press("role:button[Send]");
  await app.waitUntil(() => app.storage()["reject-once"] === "done");
  await app.waitUntil(() => app.count("role:button[Send]") > 0);
  await sent(app);
  expect(app.storage().worktree).toBe('{"path":"/laptop/app","branch":"try-this","from":"main"}');
  expect(app.storage()["worktrees-made"]).toBe("1");
  expect(app.storage().created).toBe('{"node":"laptop","path":"/worktrees/try-this"}');
});

test("a phone goes to the conversation pressed in the drawer, which closes", async () => {
  const app = await open("./DraftPlaceProbe.tsx", outer);
  const drawer = () => {
    const x = app.layout("id:network-page")?.x ?? -1;
    return x >= 0 && x < outer.width;
  };
  // The driver types in the frame that focuses, before the box's text is the
  // platform's: words that begin as that text does would be read as it.
  for (const [id, title, other, words, kept] of [
    ["first", "Synthetic first", "Synthetic second", "one ", "one "],
    ["second", "Synthetic second", "Synthetic first", "two ", "two "],
    ["first", "Synthetic first", "Synthetic second", "more", "one more"],
  ] as const) {
    await app.press("label:Toggle Sidebar");
    await app.waitUntil(drawer);
    await app.press(`id:sidebar-row:${id} >> role:button >> nth=0`);
    await app.waitUntil(() => !drawer());
    expect(app.storage().opened).toBe(id);
    // With the drawer away, the only title is the open conversation's.
    expect(app.count(title)).toBe(1);
    expect(app.count(other)).toBe(0);
    await app.type(editor, words);
    expect(await app.value(editor)).toBe(kept);
  }
});

test("a phone keeps the model in sight, clear of what is after it", async () => {
  const app = await open("./DraftPlaceProbe.tsx", { ...outer, width: 320 });
  const model = "id:message >> id:agent-model-picker";
  await startNew(app);
  // The microphone is where send is, until there is something to send.
  for (const [words, after] of [
    [" ", "id:message:microphone"],
    ["Synthetic message", "role:button[Send]"],
  ] as const) {
    await app.type(editor, words);
    await app.waitFor(after);
    await app.waitUntil(() => (app.layout(model)?.width ?? 0) > 0);
    const { x, width } = app.layout(model)!;
    expect(x + width <= app.layout(after)!.x).toBe(true);
  }
});

test("what is written and not sent is there again, each conversation's its own", async () => {
  const app = await open("./DraftPlaceProbe.tsx", outer);
  await openRow(app, "Synthetic first");
  await app.type(editor, "Unsent in the first");
  await openRow(app, "Synthetic second");
  expect(app.count("Unsent in the first")).toBe(0);
  await app.type(editor, "Unsent in the second");
  await startNew(app);
  await app.type(editor, "Unsent and new");
  await openRow(app, "Synthetic first");
  await app.waitFor("Unsent in the first");
  await app.waitUntil(() => drafts(app).includes("Unsent and new"));

  const again = await open("./DraftPlaceProbe.tsx", { ...outer, storage: app.storage() });
  await openRow(again, "Synthetic second");
  await again.waitFor("Unsent in the second");
  await startNew(again);
  await again.waitFor("Unsent and new");
  await openRow(again, "Synthetic first");
  await again.waitFor("Unsent in the first");
  await sent(again);
  expect(again.storage().sent).toBe("Unsent in the first");
  await again.waitUntil(() => !drafts(again).includes("in the first"));
  expect(drafts(again).includes("in the second")).toBe(true);
});

// Meant so, as on web: the page is one, and changing where it starts must not
// take the words away. Another Network's page does not have them.
test("what is written for a new conversation stays when its machine is changed", async () => {
  const app = await open("./DraftPlaceProbe.tsx", outer);
  await startNew(app);
  await app.type(editor, "Synthetic message");
  await option(app, "Machine");
  await app.press("server");
  await option(app, "Project");
  await app.waitFor("api");
  expect(await app.value(editor)).toBe("Synthetic message");
});

const place = "id:start-place";
const goesTo =
  "Goes to the conversation already made for this message: Synthetic made, in /worktrees/try-this on laptop";
async function newWorktree(app: App, name: string) {
  await option(app, "Project");
  await app.press("app");
  await app.waitFor(place);
  await option(app, "Checkout");
  await app.press("role:button[Checkout]");
  await app.press("New worktree");
  if (name) await app.type("label:Branch name", name);
  await app.press("role:button[Save]");
  await app.type(editor, "Synthetic message");
}

// refused presses Send where nothing may go out.
async function refused(app: App) {
  const why = await app.press("role:button[Send]").then(() => "", String);
  expect(why.includes("is disabled")).toBe(true);
  expect(app.storage().created).toBe(undefined);
}

test("a worktree made as the link was lost is used, under the name that was shown", async () => {
  const app = await open("./DraftPlaceProbe.tsx", {
    ...outer,
    storage: { "lose-answer": "yes", "reject-message": "yes" },
  });
  await startNew(app);
  await newWorktree(app, "");
  await app.press("role:button[Send]");
  await app.waitFor("Error: Synthetic delivery failure");
  const { branch } = JSON.parse(app.storage().worktree);
  await app.waitFor(
    `Goes to the conversation already made for this message: Synthetic made, in /worktrees/${branch} on laptop`,
  );
  await sent(app);
  expect(app.storage()["worktrees-made"]).toBe("1");
  expect(app.storage().created).toBe(`{"node":"laptop","path":"/worktrees/${branch}"}`);
});

test("nothing is said in a worktree that was cut short", async () => {
  const app = await open("./DraftPlaceProbe.tsx", {
    ...outer,
    storage: { "lose-answer": "yes", "cut-short": "yes" },
  });
  await startNew(app);
  await newWorktree(app, "try-this");
  await app.press("role:button[Send]");
  await app.waitUntil(() => app.storage()["cut-short"] === "done");
  await app.waitUntil(() => app.count("role:button[Send]") > 0);
  expect(app.storage().sent).toBe(undefined);
  expect(await app.value(editor)).toBe("Synthetic message");
});

test("nothing is sent before the project's history and checkouts are read", async () => {
  // The project's last conversation ran in a worktree of its own: so does this.
  for (const [slow, worktrees] of [
    ["slow-history", "1"],
    ["slow-list", undefined],
  ] as const) {
    const app = await open("./DraftPlaceProbe.tsx", { ...outer, storage: { [slow]: "yes" } });
    await startNew(app);
    await app.type(editor, "Synthetic message");
    await option(app, "Project");
    await app.press("app");
    await app.waitUntil(() => app.storage()[slow] === "done");
    await refused(app);
    await app.waitFor(place);
    await sent(app);
    expect(app.storage()["worktrees-made"]).toBe(worktrees);
  }

  const failed = await open("./DraftPlaceProbe.tsx", { ...outer, storage: { "fail-list": "yes" } });
  await startNew(failed);
  await failed.type(editor, "Synthetic message");
  await option(failed, "Project");
  await failed.press("app");
  await failed.waitFor("role:button[Use the project's own directory]");
  await refused(failed);
  await failed.press("role:button[Use the project's own directory]");
  await failed.waitFor(place);
  await sent(failed);
  expect(failed.storage().created).toBe('{"node":"laptop","path":"/laptop/app"}');
});

test("nothing is sent while the machine changes, and a failed change moves nothing", async () => {
  const app = await open("./DraftPlaceProbe.tsx", { ...outer, storage: { "fail-switch": "yes" } });
  await startNew(app);
  await app.type(editor, "Synthetic message");
  await option(app, "Project");
  await app.press("app");
  await app.waitFor(place);
  await option(app, "Machine");
  await app.press("server");
  await refused(app);
  await app.waitFor("Error: Synthetic switch failure");
  await app.waitFor("Starts in /laptop/app on laptop");
  await sent(app);
  expect(app.storage().created).toBe('{"node":"laptop","path":"/laptop/app"}');
});

test("a machine chosen while the app comes back waits, and a notification pressed since counts", async () => {
  const app = await open("./DraftPlaceProbe.tsx", outer);
  await startNew(app);
  await app.keyboard.press("mod+shift+1");
  await option(app, "Machine");
  await app.press("server");
  await app.waitFor("Changing the machine…");
  await app.keyboard.press("mod+shift+3");
  await app.keyboard.press("mod+shift+2");
  await app.waitUntil(() => app.count("Changing the machine…") === 0);
  expect(app.storage().switched).toBe(undefined);
  await app.keyboard.press("mod+shift+1");
  await option(app, "Machine");
  await app.press("server");
  await app.waitFor("Changing the machine…");
  await app.keyboard.press("mod+shift+2");
  await app.waitUntil(() => app.storage().switched === "server");
  expect(app.texts().some((text) => text.includes("is changing"))).toBe(false);
});

test("each machine has its own project, whatever is pressed while one is left", async () => {
  const app = await open("./DraftPlaceProbe.tsx", {
    ...outer,
    storage: { "slow-switch": "laptop" },
  });
  await startNew(app);
  await app.type(editor, "Synthetic message");
  await option(app, "Project");
  await app.press("app");
  await option(app, "Machine");
  await app.press("server");
  await app.waitFor("Starts on server, outside any project");
  await option(app, "Project");
  await app.press("api");
  await app.waitFor("Starts in /server/api on server");
  await option(app, "Machine");
  await app.press("laptop");
  await app.press("label:Options");
  const why = await app.press("Machine").then(() => "", String);
  expect(why.includes("is disabled")).toBe(true);
  await app.keyboard.press("escape");
  await app.waitFor("Starts in /laptop/app on laptop");
  await sent(app);
  expect(app.storage().created).toBe('{"node":"laptop","path":"/laptop/app"}');
});

test("a mounted phone draft follows the sidebar project across the Node change and next frame", async () => {
  const app = await open("./DraftPlaceProbe.tsx", {
    ...outer,
    storage: { "reject-message": "yes" },
  });
  await startNew(app);
  await option(app, "Project");
  await app.press("app");
  await app.type(editor, "Synthetic message");
  await app.press("role:button[Send]");
  await app.waitFor("Error: Synthetic delivery failure");
  expect(app.storage().created).toBe('{"node":"laptop","path":"/laptop/app"}');
  expect(app.storage()["sent-origin"]).toBe("laptop/made-1");
  await option(app, "Machine");
  await app.press("server");
  await app.waitFor("Starts on server, outside any project");
  await app.press("label:Toggle Sidebar");
  await app.press("role:button[New conversation in site]");
  // Wait for the destination frame, whether it restored a session or chose a new place.
  await app.waitUntil(
    () => !!app.count("id:made-place") || !!app.count("Starts in /laptop/site on laptop"),
  );
  await sent(app);
  expect(app.storage().created).toBe('{"node":"laptop","path":"/laptop/site"}');
  expect(app.storage()["conversations-made"]).toBe("2");
  expect(app.storage()["sent-origin"]).toBe("laptop/made-2");
  expect(app.storage()["sent-to"]).toBe("made-2");
  expect(app.storage().sent).toBe("Synthetic message");
});

test("a conversation whose message failed is used again, after leaving and coming back", async () => {
  const app = await open("./DraftPlaceProbe.tsx", {
    ...outer,
    storage: { "reject-message": "yes" },
  });
  await startNew(app);
  await newWorktree(app, "try-this");
  await app.press("role:button[Send]");
  await app.waitFor("Error: Synthetic delivery failure");
  await openRow(app, "Synthetic second");
  await startNew(app);
  await app.waitFor("Synthetic message");
  await app.waitFor(goesTo);
  // Looked at and saved as it was, it is the same place.
  await option(app, "Checkout");
  await app.press("role:button[Save]");
  await sent(app);
  expect(app.storage()["worktrees-made"]).toBe("1");
  expect(app.storage()["conversations-made"]).toBe("1");
});

// failing starts in a new worktree a message that then cannot be delivered.
async function failing(storage: Record<string, string> = {}, name = "try-this") {
  const app = await open("./DraftPlaceProbe.tsx", {
    ...outer,
    storage: { "reject-message": "yes", ...storage },
  });
  await startNew(app);
  await newWorktree(app, name);
  await app.press("role:button[Send]");
  await app.waitFor("Error: Synthetic delivery failure");
  return app;
}
async function clear(app: App) {
  // Typing takes the focus back.
  await app.type(editor, "x");
  await app.keyboard.press("mod+a");
  await app.keyboard.press("backspace");
  await app.waitFor("id:message:microphone");
  expect(await app.value(editor)).toBe("");
}

test("a message given up takes what was made for it along: the next has its own", async () => {
  const app = await failing();
  await app.waitFor(goesTo);
  await clear(app);
  await app.waitUntil(() => !app.count("id:made-place"));
  await app.type(editor, "Another message");
  await sent(app);
  expect(app.storage()["sent-to"]).toBe("made-2");
  expect(app.storage()["worktrees-made"]).toBe("2");
  expect(app.storage().created.includes("try-this")).toBe(false);
});

test("a conversation used since its message failed is not used for it again", async () => {
  // Used on this device, and on another that this one has not heard from.
  const here = await failing();
  await here.press("label:Toggle Sidebar");
  await here.press("id:sidebar-row:made-1 >> role:button >> nth=0");
  await here.waitFor("label:Conversation actions");
  await here.type(editor, "Said there");
  await here.press("role:button[Send]");
  await here.waitUntil(() => here.storage()["sent-in"] === "made-1");
  expect(here.storage()["sent-origin"]).toBe("laptop/made-1");
  await startNew(here);
  await here.waitFor("Synthetic message");
  await here.waitFor(place);
  await here.press("role:button[Send]");
  await here.waitUntil(() => here.storage().sent === "Synthetic message");
  expect(here.storage()["sent-to"]).toBe("made-2");
  expect(here.storage()["worktrees-made"]).toBe("2");

  const away = await failing({ "used-elsewhere": "yes" });
  await away.press("role:button[Send]");
  await away.waitFor(
    "The conversation made for this message was used or archived since, so nothing was sent there. Send again to start another.",
  );
  expect(away.count("id:made-place")).toBe(0);
  expect(away.storage().sent).toBe(undefined);
  await away.waitFor(place);
  await sent(away);
  expect(away.storage()["sent-to"]).toBe("made-2");
  expect(away.storage()["worktrees-made"]).toBe("2");
});

test("nothing is sent where the Node does not say how the conversation is", async () => {
  const app = await failing({ "no-answer": "yes" });
  await app.press("role:button[Send]");
  await app.waitFor("Error: Synthetic silence");
  expect(app.storage().sent).toBe(undefined);
  await sent(app);
  expect(app.storage()["sent-to"]).toBe("made-1");
  expect(app.storage()["conversations-made"]).toBe("1");
});

test("a conversation whose creation was unknown is kept while its words are written anew", async () => {
  const app = await open("./DraftPlaceProbe.tsx", {
    ...outer,
    storage: { "unknown-creation": "yes" },
  });
  await startNew(app);
  await newWorktree(app, "try-this");
  await app.press("role:button[Send]");
  await app.waitFor("role:button[Check creation outcome]");
  await clear(app);
  await app.type(editor, "Another message");
  await app.press("role:button[Check creation outcome]");
  // Where it goes is said, for these are not the words it was made for.
  await app.waitFor(goesTo);
  await sent(app);
  expect(app.storage()["sent-to"]).toBe("made-1");
  expect(app.storage()["conversations-made"]).toBe("1");
});

test("a worktree git cannot read yet is waited for, and its message sent there", async () => {
  const app = await open("./DraftPlaceProbe.tsx", {
    ...outer,
    storage: { "lose-answer": "yes", unread: "yes" },
  });
  await startNew(app);
  await newWorktree(app, "try-this");
  await app.press("role:button[Send]");
  await app.waitFor(
    "Error: The worktree try-this (/worktrees/try-this) is not ready: its files may still be being written. Nothing was sent. Send again in a moment; if it stays so, choose another checkout or branch name.",
  );
  await sent(app);
  expect(app.storage()["sent-to"]).toBe("made-1");
  expect(app.storage()["worktrees-made"]).toBe("1");
});

test("a branch left without its worktree does not keep a message with no name of its own", async () => {
  const app = await open("./DraftPlaceProbe.tsx", { ...outer, storage: { "branch-alone": "yes" } });
  await startNew(app);
  await newWorktree(app, "");
  await sent(app);
  expect(app.storage()["worktrees-made"]).toBe("1");
});

test("hidden phone options do not add empty gaps above the composer in the dock", async () => {
  const app = await open("./DraftPlaceProbe.tsx", outer);
  await startNew(app);
  await app.waitFor("id:start-place");
  const startPlace = app.layout("id:start-place")!;
  const composer = app.layout("id:message")!;
  // Only NewDraft's own gap-3 (12pt) sits between start-place and the composer, not gaps from hidden pickers.
  expect(composer.y - (startPlace.y + startPlace.height)).toBeLessThanOrEqual(16);
});
