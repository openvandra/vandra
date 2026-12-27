import { Uncertain } from "@openvandra/keywire/state";
import { ProviderKind } from "@vandra/app";
import { expect, open, test } from "nsh/test";
import { machine, paired } from "./src/client/resume-machines.ts";

for (const first of ["rename", "keep", "revoke", "save", "delete"] as const) {
  test(`${first} keeps its lock through Dismiss and allows one explicit retry or abandonment`, async () => {
    const { client, cluster } = await paired([machine(9, {})]);
    try {
      let requests = 0;
      let original: Uint8Array | undefined;
      let command = "";
      let sameRequest = false;
      let answer: "pending" | "failed" | "unknown" | "accepted" = "pending";
      const checks: number[] = [];
      Object.assign(client.network!.activeNode()!.remote, {
        command: async (name: string, data: Uint8Array) => {
          requests++;
          if (requests === 1) {
            command = name;
            original = data.slice();
          } else if (requests === 2 && original) {
            // Assert only a boolean so a mismatch cannot print the provider payload.
            sameRequest =
              command === name &&
              original.length === data.length &&
              original.every((byte, i) => byte === data[i]);
          }
          if (requests <= 2) throw new Uncertain(new Uint8Array(16).fill(requests), "Lost reply");
          return { accepted: true };
        },
        outcome: async (id: Uint8Array) => {
          checks.push(id[0]!);
          if (answer === "failed") throw new Error("Connection lost");
          return { state: answer };
        },
      });
      const provider = {
        id: "a",
        name: "Sample",
        kind: ProviderKind.ACCOUNT,
        models: { sample: ["original"] },
        dialects: ["sample"],
        secret: "synthetic-provider-key",
        local: false,
        noKey: false,
      };
      const version = { updatedMs: 1n, keyVersion: "one" };
      const writes = {
        rename: (key: string) => client.renameDevice(key, "New name"),
        keep: (key: string) => client.keepDevice(key),
        revoke: (key: string) => client.revokeDevice(key),
        save: (id: string) =>
          client.saveProvider(id === provider.id ? provider : { ...provider, id }),
        delete: (id: string) => client.deleteProvider(id, version),
      };
      const device = first !== "save" && first !== "delete";
      const other =
        first === "rename"
          ? (key: string) => client.renameDevice(key, "Another name")
          : writes[
              ({ keep: "revoke", revoke: "keep", save: "delete", delete: "save" } as const)[first]
            ];
      const status = () =>
        device
          ? client.snapshot.deviceCommandActions?.get("a")?.get(first)
          : client.snapshot.providerCommandActions?.get("a")?.get(first);
      const recovery = () => status()?.recovery;
      const started = writes[first]("a").catch((error) => error);
      expect(status()?.phase).toBe("pending");
      await expect(other("a")).rejects.toThrow();
      expect((await started) instanceof Uncertain).toBe(true);
      provider.models.sample[0] = "edited";
      provider.secret = "edited-synthetic-key";
      version.updatedMs = 2n;
      expect(recovery()?.status).toBe("unchecked");
      for (const state of ["pending", "failed"] as const) {
        answer = state;
        const checking = recovery()!
          .check()
          .catch(() => {});
        expect(recovery()?.status).toBe("checking");
        expect(recovery()!.abandon()).toBe(false);
        await checking;
        expect(recovery()?.status).toBe(state);
        expect(recovery()!.abandon()).toBe(false);
        await expect(recovery()!.retry()).rejects.toThrow();
        await expect(writes[first]("a")).rejects.toThrow();
        await expect(other("a")).rejects.toThrow();
      }

      answer = "unknown";
      await recovery()!.check();
      expect(recovery()?.status).toBe("missing");
      if (device) client.abandonDeviceCommand("a", first);
      else client.abandonProviderCommand("a", first);
      expect(status()?.phase).toBe("uncertain");
      expect(status()?.error).toBeUndefined();
      await expect(writes[first]("a")).rejects.toThrow();
      await expect(other("a")).rejects.toThrow();
      expect(requests).toBe(1);

      const choice = recovery()!;
      expect(choice.status).toBe("missing");
      const retry = choice.retry().catch((error) => error);
      const duplicate = choice.retry().catch((error) => error);
      const opposite = other("a").catch((error) => error);
      expect(status()?.phase).toBe("pending");
      expect((await duplicate) instanceof Error).toBe(true);
      expect((await opposite) instanceof Error).toBe(true);
      expect((await retry) instanceof Uncertain).toBe(true);
      expect(requests).toBe(2);
      expect(sameRequest).toBe(true);

      await recovery()!.check();
      expect(checks).toEqual([1, 1, 1, 2]);
      expect(recovery()?.status).toBe("missing");
      await other("b");
      if (first === "keep" || first === "revoke") await client.renameDevice("a", "Independent");
      const before = requests;
      expect(choice.abandon()).toBe(false);
      expect(recovery()!.abandon()).toBe(true);
      expect(recovery()).toBeUndefined();
      expect(requests).toBe(before);
      await other("a");
      expect(requests).toBe(before + 1);
    } finally {
      await client.close();
      cluster.restore();
    }
  });
}

const options = { platform: "macos" as const, width: 1050, height: 930 };
test("device menus block both decisions while pending and after dismissing an unknown result", async () => {
  const app = await open("./ActionLocksProbe.tsx", options);
  await app.press("id:device-menu-a");
  await app.press("id:device-keep-a");
  await app.waitUntil(() => app.storage().started === "keep");
  await app.press("id:device-menu-a");
  const revoke = "id:device-revoke-a";
  await app.waitFor(revoke);
  expect(app.enabled(revoke)).toBe(false);
  expect(app.enabled("id:device-rename-a")).toBe(true);
  await app.keyboard.press("escape");
  await app.press("id:lost-reply");
  await app.waitFor("role:button[Dismiss]");
  await app.press("role:button[Dismiss]");
  await app.waitFor("role:button[Dismiss]", { state: "gone" });
  await app.waitFor("role:button[Check again]");
  await app.press("id:device-menu-a");
  expect(app.enabled("id:device-keep-a")).toBe(false);
  expect(app.enabled(revoke)).toBe(false);
});

for (const op of ["save", "delete"] as const)
  test(`provider ${op} blocks the other action before and after Dismiss`, async () => {
    const app = await open("./ActionLocksProbe.tsx", options);
    await app.press("id:show-provider");
    await app.waitFor("id:provider-save");
    expect(app.enabled("id:provider-save")).toBe(true);
    await app.press(`id:provider-${op}`);
    if (op === "delete") {
      await app.press("id:provider-confirm-delete");
      await app.press("id:provider-cancel-delete");
    }
    await app.waitUntil(() => app.storage().started === op);
    expect(app.enabled(op === "save" ? "id:provider-delete" : "id:provider-save")).toBe(false);
    await app.press("id:lost-reply");
    await app.waitFor("role:button[Dismiss]");
    await app.press("role:button[Dismiss]");
    await app.waitFor("role:button[Dismiss]", { state: "gone" });
    await app.waitFor("role:button[Check again]");
    expect(app.enabled("id:provider-delete")).toBe(false);
    expect(app.enabled("id:provider-save")).toBe(false);
  });
