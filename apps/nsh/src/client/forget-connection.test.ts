import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";

const settled = () => new Promise((resolve) => setTimeout(resolve, 20));

// paired is a client whose pairing is read, and deleted, when a test says so.
function paired() {
  const store = memoryDeviceStore();
  let loads = 0;
  let load = () => {};
  let clear = (_cause?: Error) => {};
  const loading = new Promise<void>((resolve) => {
    load = resolve;
  });
  const clearing = new Promise<void>((resolve, reject) => {
    clear = (cause) => (cause ? reject(cause) : resolve());
  });
  // It can fail before anything waits for it.
  clearing.catch(() => {});
  store.load = async () => {
    loads++;
    await loading;
    return undefined;
  };
  store.clear = () => clearing;
  const client = new NativeClient(store);
  client.snapshot = { ...client.snapshot, phase: "paired" };
  return { client, load, clear, loads: () => loads };
}

test("a pairing that cannot be deleted connects again, though it was connecting then", async () => {
  const { client, load, clear, loads } = paired();
  void client.resume();
  await settled();
  const forgetting = client.forget().then(
    () => "",
    (cause) => String(cause),
  );
  clear(new Error("Synthetic keychain failure"));
  await settled();
  load();
  expect(await forgetting).toBe("Error: Synthetic keychain failure");
  await settled();
  // The interrupted connect stops after its first load, and the retry reads twice.
  expect(loads()).toBe(3);
});

test("nothing connects while a pairing is being deleted", async () => {
  const { client, clear, loads } = paired();
  const forgetting = client.forget();
  await settled();
  void client.resume();
  await settled();
  expect(loads()).toBe(0);
  clear();
  await forgetting;
  expect(client.snapshot.phase).toBe("unpaired");
});

test("a confirmation from before a resume cannot clear the reopened pairing", async () => {
  const { client, load, clear } = paired();
  const version = client.snapshot.pairingVersion;
  expect(version).toBe(0);
  const resume = client.resume();
  load();
  await resume;
  clear();
  await expect(client.forget(version)).rejects.toThrow("pairing changed");
  await client.close();
});
