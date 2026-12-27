import { Uncertain } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { DeviceCommands } from "./device-commands.ts";

const epoch = new Uint8Array([1]);
const digest = new Uint8Array([2]);
test("uncertain device commands block retries until an authoritative outcome", async () => {
  const commands = new DeviceCommands(() => {});
  await expect(
    commands.run("node", "device", "rename", async () => {
      throw new Uncertain(new Uint8Array([3]), "Synthetic lost outcome");
    }),
  ).rejects.toThrow();
  const held = commands.snapshot("node");
  await expect(
    commands.run("node", "device", "rename", async () => ({ accepted: true })),
  ).rejects.toThrow("not been reconciled");
  // Different actions on the same device do not block each other.
  await commands.run("node", "device", "keep", async () => ({ accepted: true }));
  await commands.check("node", "device", { outcome: async () => ({ state: "unknown", epoch }) });
  expect(commands.snapshot("node").get("device")?.phase).toBe("uncertain");
  await commands.check("node", "device", { outcome: async () => ({ state: "pending", epoch }) });
  expect(commands.snapshot("node").get("device")?.phase).toBe("uncertain");
  await commands.check("node", "device", {
    outcome: async (id) => {
      expect(id[0]).toBe(3);
      return { state: "accepted", epoch, digest };
    },
  });
  expect(commands.snapshot("node").get("device")?.phase).toBe("accepted");
  expect(held.get("device")?.phase).toBe("uncertain");
  await commands.run("node", "device", "rename", async () => ({ accepted: true }));
});
test("device reconciliation preserves failures and scopes guards to the Node", async () => {
  const commands = new DeviceCommands(() => {});
  await expect(
    commands.run("one", "device", "keep", async () => {
      throw new Uncertain(new Uint8Array([4]), "Synthetic lost outcome");
    }),
  ).rejects.toThrow();
  await commands.run("two", "device", "rename", async () => ({ accepted: true }));
  await expect(
    commands.check("one", "device", {
      outcome: async () => {
        throw new Error("Disconnected");
      },
    }),
  ).rejects.toThrow();
  expect(commands.snapshot("one").get("device")?.phase).toBe("uncertain");
  await commands.check("one", "device", {
    outcome: async () => ({
      state: "rejected",
      epoch,
      digest,
      code: "denied",
      message: "Refused by Node",
    }),
  });
  expect(commands.snapshot("one").get("device")?.error).toBe("Refused by Node");
  await expect(
    commands.run("one", "device", "keep", async () => ({
      accepted: false,
      code: "invalid",
      message: "Not temporary",
    })),
  ).rejects.toThrow("Not temporary");
  expect(commands.snapshot("one").get("device")?.phase).toBe("rejected");
});

test("device command guards evict settled entries and keep unsettled entries bounded", async () => {
  const commands = new DeviceCommands(() => {});
  let finish!: () => void;
  const first = commands.run("node", "device", "rename", async () => {
    await new Promise<void>((resolve) => {
      finish = resolve;
    });
    return { accepted: true };
  });
  // Same resource + same action is blocked while pending.
  await expect(
    commands.run("node", "device", "rename", async () => ({ accepted: true })),
  ).rejects.toThrow("not been reconciled");
  // Different action on the same resource runs freely.
  await commands.run("node", "device", "keep", async () => ({ accepted: true }));
  finish();
  await first;
  // Settled commands auto-evict beyond 500 without failing.
  for (let i = 0; i < 510; i++)
    await commands.run("node", `device-${i}`, "rename", async () => ({ accepted: true }));
  // Unsettled (uncertain) entries are never evicted and enforce the 500 cap.
  const uncertainOnly = new DeviceCommands(() => {});
  for (let i = 0; i < 500; i++) {
    await expect(
      uncertainOnly.run("node", `u-${i}`, "revoke", async () => {
        throw new Uncertain(new Uint8Array([i & 0xff]), "lost");
      }),
    ).rejects.toThrow();
  }
  await expect(
    uncertainOnly.run("node", "overflow", "revoke", async () => ({ accepted: true })),
  ).rejects.toThrow("Too many");
});
