import { expect, open, test } from "nsh/test";

test("composer uploads a file and a photo and shares downloaded Node bytes", async () => {
  const staged = new Map<string, Uint8Array>();
  let shares = 0;
  let scanned = "";
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "ios",
    // NSH's headless host has no dataDir. Exercise staging and sheet dismissal
    // through its module boundary, without granting access to real files.
    modules: {
      "vandra-mobile": { "QrScanner.scan": () => scanned },
      "fs/promises": {
        mkdir: () => undefined,
        readdir: () => [],
        writeFile: (path: string, bytes: Uint8Array) =>
          staged.set(path, Uint8Array.from(Object.values(bytes))),
        unlink: (path: string) => staged.delete(path),
      },
      "nsh-extra": {
        "Share.available": () => true,
        "Share.show": (content: { files: string[] }) => {
          expect(new TextDecoder().decode(staged.get(content.files[0]))).toBe(
            "Synthetic attachment bytes.",
          );
          shares++;
          return { action: "dismissed", target: null };
        },
      },
    },
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  scanned = app.value("id:pair-link") ?? "";
  await app.paste("id:pair-link", { text: "unrelated" });
  await app.press("id:scan-pairing");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.keyboard.press("mod+shift+8");
  await app.waitUntil(() => !!state().selected);
  app.onPick((pick) => [
    {
      name: pick.kind === "images" ? "synthetic.png" : "synthetic.txt",
      type: pick.kind === "images" ? "image/png" : "text/plain",
      data:
        pick.kind === "images"
          ? Uint8Array.from(
              atob(
                "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a7V8AAAAASUVORK5CYII=",
              ),
              (c) => c.charCodeAt(0),
            )
          : new TextEncoder().encode("Synthetic attachment bytes."),
    },
  ]);
  await app.press("role:button[Add and settings]");
  await app.press("role:button[Upload files]");
  await app.press("role:button[Add and settings]");
  await app.press("role:button[Photos]");
  await app.paste("id:message:editor", { text: "say Received attachments." });
  await app.press("id:message:submit");
  const files = (): { name: string; blob: string }[] =>
    Object.values(state().attachments).flat() as never;
  await app.waitUntil(() => files().length === 2 && state().sessions[0].state === 1, {
    timeout: 15000,
  });
  expect(files().map((f) => f.name)).toEqual(["synthetic.txt", "synthetic.png"]);
  await app.paste("id:message:editor", { text: 'call show_files {"paths":["synthetic.txt"]}' });
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().items.some((i: { tool: string }) => i.tool === "show_files") &&
      state().sessions[0].state === 1,
  );
  await app.keyboard.press("mod+shift+3");
  await app.waitUntil(() => !!app.storage().download || !!app.storage()["download-error"]);
  if (app.storage()["download-error"]) throw new Error(app.storage()["download-error"]);
  expect(app.storage().download).toBe("Synthetic attachment bytes.");
  await app.keyboard.press("mod+shift+4");
  await app.waitUntil(() => app.storage().shared === "done" || !!app.storage()["share-error"]);
  if (app.storage()["share-error"]) throw new Error(app.storage()["share-error"]);
  expect(shares).toBe(1);
  expect(staged.size).toBe(0);
  await app.keyboard.press("mod+shift+0");
  await app.waitUntil(() => state().phase === "unpaired");
}, 60000);
