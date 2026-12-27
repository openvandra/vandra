import { create } from "@bufbuild/protobuf";
import { SharedSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { AnonymousShares } from "./anonymous.ts";
import { generateIdentity } from "./pair.ts";

const shared = (id: number) =>
  create(SharedSchema, {
    id: new Uint8Array(16).fill(id),
    share: new Uint8Array([1]),
    reach: { network: new Uint8Array(32), nodeKey: new Uint8Array(32) },
    grant: { title: "Synthetic share" },
  });
function memory() {
  let value: string | null = null;
  return {
    load: async () => value,
    save: async (next: string) => {
      value = next;
    },
    delete: async () => {
      value = null;
    },
  };
}
test("anonymous shares retain separate identities across reopening and delete the last record", async () => {
  const store = memory(),
    saved = new AnonymousShares(store),
    sealed = await generateIdentity();
  await saved.save("Synthetic visitor", shared(1), sealed);
  const reopened = new AnonymousShares(store);
  await reopened.load();
  const id = reopened.list()[0].id;
  const kept = await reopened.get(id);
  expect(kept?.identity.keypair.publicKey).toEqual(sealed.publicKey);
  await reopened.remove(id);
  expect(await store.load()).toBe(null);
  expect(await reopened.get(id)).toBeUndefined();
});
test("anonymous storage rejects corruption and bounds retained identities without losing saved shares", async () => {
  const store = memory(),
    saved = new AnonymousShares(store),
    sealed = await generateIdentity();
  for (let id = 1; id <= 64; id++) await saved.save("Synthetic visitor", shared(id), sealed);
  let refused = false;
  try {
    await saved.save("Synthetic visitor", shared(65), sealed);
  } catch {
    refused = true;
  }
  expect(refused).toBe(true);
  expect(saved.list().length).toBe(64);
  for (const bad of [
    "invalid",
    JSON.stringify([
      { name: "Synthetic visitor", privateKey: "00", publicKey: "00", shared: "00" },
    ]),
    " ".repeat(65537),
  ]) {
    await store.save(bad);
    let rejected = false;
    try {
      await new AnonymousShares(store).load();
    } catch {
      rejected = true;
    }
    expect(rejected).toBe(true);
  }
});
