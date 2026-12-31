import { expect, open, test } from "nsh/test";

const MAC = { platform: "macos" as const, width: 1000, height: 760 };

test("DevicesPage dialogs stay closable and other devices stay usable when commands never reply", async () => {
  const app = await open("./LfDialogsProbe.tsx", MAC);
  await app.waitFor("id:device-menu-dev-a");

  // Open Rename on dev-a, submit (never replies), Escape must close it.
  await app.press("id:device-menu-dev-a");
  await app.waitFor("id:device-rename-dev-a");
  await app.press("id:device-rename-dev-a");
  await app.waitFor("id:device-rename-dev-a", { state: "gone" });
  await app.waitFor("id:device-name");
  await app.type("id:device-name", " Next");
  await app.press("role:button[Rename]");
  await app.waitUntil(() => app.storage()["device-rename"] === "dev-a:Laptop Next");

  await app.keyboard.press("escape");
  await app.waitFor("id:device-name", { state: "gone" });

  // While dev-a rename hangs, dev-b's menu and Rename dialog must still work:
  // reopening the dialog must reset the field value and keep change/submit live.
  await app.press("id:device-menu-dev-b");
  await app.waitFor("id:device-rename-dev-b");
  await app.press("id:device-rename-dev-b");
  await app.waitFor("id:device-rename-dev-b", { state: "gone" });
  await app.waitFor("id:device-name");
  expect(app.value("id:device-name")).toBe("Tablet");
  await app.type("id:device-name", " Two");
  expect(app.value("id:device-name")).toBe("Tablet Two");
  await app.keyboard.press("enter");
  await app.waitUntil(() => app.storage()["device-rename"] === "dev-b:Tablet Two");
  await app.press("role:button[Cancel]");
  await app.waitFor("id:device-name", { state: "gone" });

  // Revoke AlertDialog: Escape declines (never calls onRevoke).
  await app.press("id:device-menu-dev-a");
  await app.waitFor("id:device-revoke-dev-a");
  await app.press("id:device-revoke-dev-a");
  await app.waitFor("id:device-confirm-revoke");
  await app.keyboard.press("escape");
  await app.waitFor("id:device-confirm-revoke", { state: "gone" });
  expect(app.storage()["device-revoke"]).toBeUndefined();

  // Confirm Revoke (never replies): device stays listed (no fake success) and Cancel/Escape still closes.
  await app.press("id:device-menu-dev-a");
  await app.waitFor("id:device-revoke-dev-a");
  await app.press("id:device-revoke-dev-a");
  await app.waitFor("id:device-confirm-revoke");
  await app.press("id:device-confirm-revoke");
  await app.waitUntil(() => app.storage()["device-revoke"] === "dev-a");
  await app.press("role:button[Cancel]");
  await app.waitFor("id:device-confirm-revoke", { state: "gone" });
  expect(app.count("Laptop")).toBeGreaterThan(0);
});

test("AddProject dialog stays closable on Escape and Close while addProject hangs", async () => {
  const app = await open("./LfDialogsProbe.tsx", MAC);
  await app.press("id:tab-add-project");
  await app.waitFor("id:open-add-project");

  await app.press("id:open-add-project");
  await app.waitFor("notes");
  await app.press("notes");
  await app.press("role:button[Choose]");
  await app.waitUntil(() => app.storage()["add-project-called"] === "/work/sample/notes");

  // Escape must close the dialog even while choosing is pending.
  await app.keyboard.press("escape");
  await app.waitFor("id:add-project-folders", { state: "gone" });

  // Other controls on the page still work.
  await app.press("id:probe-other-btn");
  await app.waitUntil(() => app.storage()["other-clicks"] === "1");

  // Close button also closes while choosing hangs.
  await app.press("id:open-add-project");
  await app.waitFor("notes");
  await app.press("notes");
  await app.press("role:button[Choose]");
  await app.press("role:button[Close]");
  await app.waitFor("id:add-project-folders", { state: "gone" });
});

test("NetworkTitle rename dialog stays closable on Escape and Cancel while rename hangs", async () => {
  const app = await open("./LfDialogsProbe.tsx", MAC);
  await app.press("id:tab-network-title");
  await app.waitFor("Sample Net");

  await app.press("Sample Net");
  await app.waitFor("id:rename-network");
  await app.type("id:rename-network", " Next");
  await app.press("role:button[Save]");
  await app.waitUntil(() => app.storage()["network-rename"] === "Sample Net Next");

  await app.keyboard.press("escape");
  await app.waitFor("id:rename-network", { state: "gone" });

  // Reopen and close via Cancel while still pending; input must reset to current name.
  await app.press("Sample Net");
  await app.waitFor("id:rename-network");
  expect(app.value("id:rename-network")).toBe("Sample Net");
  await app.press("role:button[Cancel]");
  await app.waitFor("id:rename-network", { state: "gone" });
});

test("BrowserMediaPrompt and BrowserPage close cleanly on Escape while answer hangs and Escape declines when unanswered", async () => {
  const app = await open("./LfDialogsProbe.tsx", MAC);
  await app.press("id:tab-browser-media");
  await app.waitFor("id:browser-media-allow");

  // Click Allow (never replies), then Escape must close the dialog without sending a second Allow.
  await app.press("id:browser-media-allow");
  await app.waitUntil(() => app.storage()["media-answer-mode"] === "allow");
  await app.keyboard.press("escape");
  await app.waitFor("id:browser-media-allow", { state: "gone" });
  expect(app.storage()["media-answers"]).toBe("1");

  // Fresh prompt: pressing Escape BEFORE answering sends Block (decline), never Allow, and closes.
  await app.press("id:reset-media-ask");
  await app.waitFor("id:browser-media-allow");
  await app.keyboard.press("escape");
  await app.waitFor("id:browser-media-allow", { state: "gone" });
  expect(app.storage()["media-answer-mode"]).toBe("block");
  expect(app.storage()["media-aborted"] === "block").toBe(false);
});

test("a previous audio stream cannot start capture while a new answer hangs", async () => {
  const app = await open("./LfDialogsProbe.tsx", MAC);
  await app.press("id:tab-browser-media");
  await app.press("id:browser-media-allow");
  await app.waitUntil(() => app.storage()["media-answer-mode"] === "allow");
  await app.keyboard.press("escape");
  await app.waitFor("id:browser-media-allow", { state: "gone" });
  expect(app.storage()["microphone-start"]).toBeUndefined();
});

test("checking an unknown media answer cannot permit another submission", async () => {
  const app = await open("./LfDialogsProbe.tsx", MAC);
  await app.press("id:tab-browser-media");
  await app.keyboard.press("escape");
  await app.waitFor("id:browser-media-allow", { state: "gone" });
  await app.press("id:reset-media-ask");
  await app.press("id:browser-media-allow");
  await app.press("role:button[Check again]");
  await expect(app.press("id:browser-media-allow")).rejects.toThrow("is disabled");
  expect(app.storage()["media-answers"]).toBe("2");
});

test("security actions lock only the triggering button and AlertDialogs stay closable", async () => {
  const app = await open("./LfDialogsProbe.tsx", MAC);

  // PasswordPage: allow typing, but wait for Turn off before saving a new password.
  await app.press("id:tab-password");
  await app.waitFor("id:network-password");
  await app.press("role:button[Turn off]");
  await app.waitUntil(() => app.storage()["password-change"] === "cleared");
  await app.type("id:network-password", "new-secret-pass");
  await expect(app.press("id:password-save")).rejects.toThrow("is disabled");
  await app.press("id:resolve-password");
  await app.press("id:password-save");
  await app.waitUntil(() => app.storage()["password-change"] === "set");

  // LendingSettings: revoking Grant One locks only Revoke, not the Lending switch, and does not fake-remove Grant One.
  await app.press("id:tab-lending");
  await app.waitFor("Grant One");
  await app.press("role:button[Revoke]");
  await app.waitUntil(() => app.storage()["lending-revoke"] === "1");
  expect(app.count("Grant One")).toBeGreaterThan(0);
  await app.press("role:switch");
  await app.waitUntil(() => app.storage()["lending-participation"] === "true");

  // UpdatesPage: installing update only locks Update to 1.1.0, not Check for updates.
  await app.press("id:tab-updates");
  await app.waitFor("role:button[Update to 1.1.0]");
  await app.press("role:button[Update to 1.1.0]");
  await app.waitUntil(() => app.storage()["update-install-called"] === "true");
  await app.press("role:button[Check for updates]");
  await app.waitUntil(() => app.storage()["update-check-called"] === "true");

  // AnonymousWorkspace: Forget AlertDialog stays closable while forget hangs and Back stays enabled.
  await app.press("id:tab-anonymous");
  await app.waitFor("Saved share");
  await app.press("role:button[Forget]");
  await app.waitFor("role:button[Forget saved share]");
  await app.press("role:button[Forget saved share]");
  await app.waitUntil(() => app.storage()["anon-forget-called"] === "true");
  await app.keyboard.press("escape");
  await app.waitFor("role:button[Forget saved share]", { state: "gone" });
  await app.press("role:button[Back to Networks]");
  await app.waitUntil(() => app.storage()["anon-back"] === "true");
});

test("Conversation rename dialog stays closable while pending", async () => {
  const app = await open("./LfDialogsProbe.tsx", MAC);
  await app.press("id:tab-rename-session");
  await app.waitFor("id:open-rename-session");
  await app.press("id:open-rename-session");
  await app.waitFor("id:conversation-title");
  await app.press("role:button[Rename]");
  await app.waitUntil(() => app.storage()["session-rename"] === "Sample chat");
  await app.keyboard.press("escape");
  await app.waitFor("id:conversation-title", { state: "gone" });
  await app.waitFor("Rename still running in background");
});

test("Conversation non-send toolbar popovers stay independent and closable when change hangs", async () => {
  const app = await open("./LfDialogsProbe.tsx", MAC);
  await app.press("id:tab-conversation");
  await app.waitFor("text:Ask");

  // Open Permissions popover and choose Full (hangs forever).
  await app.press("text:Ask");
  await app.waitFor("Full");
  await app.press("Full");
  await app.waitUntil(() => app.storage()["conv-set-permission"] === "full");

  // While setPermission hangs, the Model picker popover must still open and close on Escape.
  await app.press("text:Model 1");
  await app.waitFor("text:Model 1");
  await app.keyboard.press("escape");
  await app.press("id:probe-other-btn");
  await app.waitUntil(() => app.storage()["other-clicks"] === "1");
});

test("ExitSettings and PasswordPage preserve drafts edited while a delayed save succeeds and clear when unedited", async () => {
  const app = await open("./LfDialogsProbe.tsx", MAC);

  // ExitSettings: submit draft A, edit both fields to B while pending, resolve A -> B stays intact.
  await app.press("id:tab-exits");
  await app.waitFor("id:exit-code");
  await app.type("id:exit-code", "vandra-exit:first");
  await app.type("id:exit-addresses", "host-a:7879");
  await app.press("id:exit-add");
  await app.waitUntil(() => app.storage()["exit-add-last"] === "vandra-exit:first|host-a:7879");

  await app.type("id:exit-code", "-next");
  await app.type("id:exit-addresses", ",host-b:7879");
  await app.press("id:resolve-exit-add");
  await app.waitFor("id:exit-add");

  // Re-submitting without retyping proves both edited fields survived A's delayed completion.
  await app.press("id:exit-add");
  await app.waitUntil(
    () => app.storage()["exit-add-last"] === "vandra-exit:first-next|host-a:7879,host-b:7879",
  );

  // Do NOT edit while B is pending; resolving B must clear both fields so Add becomes disabled.
  await app.press("id:resolve-exit-add");
  await expect(app.press("id:exit-add")).rejects.toThrow("is disabled");

  // PasswordPage: type A, save (delayed), edit to B while pending, resolve A -> B stays intact.
  await app.press("id:tab-password");
  await app.waitFor("id:network-password");
  await app.type("id:network-password", "first-secret");
  await app.press("id:password-save");
  await app.waitUntil(() => app.storage()["password-last-value"] === "first-secret");

  await app.type("id:network-password", "-next");
  await app.press("id:resolve-password");
  await app.press("id:password-save");
  await app.waitUntil(() => app.storage()["password-last-value"] === "first-secret-next");

  // Resolving without further edits clears the password field so Save becomes disabled.
  await app.press("id:resolve-password");
  await expect(app.press("id:password-save")).rejects.toThrow("is disabled");
});
