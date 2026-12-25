import { create } from "@bufbuild/protobuf";
import { generateSealedKeypair } from "@openvandra/keywire";
import { SharedSchema } from "@vandra/app";
import { afterEach, expect, test, vi } from "vitest";
import { storage } from "../node/storageFixture.ts";
import {
  anonymousShareLimit,
  anonymousShares,
  loadAnonymousShare,
  removeAnonymousShare,
  saveAnonymousShare,
} from "./anonymousShares.ts";

afterEach(() => {
  vi.unstubAllGlobals();
});
const shared = (n: number) =>
  create(SharedSchema, {
    id: new Uint8Array(16).fill(n),
    share: Uint8Array.of(1),
    grant: { title: "Synthetic conversation" },
  });

test("rejects a damaged sealed identity when reopening an anonymous share", async () => {
  const db = storage();
  const keys = await generateSealedKeypair();
  await saveAnonymousShare(shared(1), "Guest", keys);
  const loaded = await loadAnonymousShare("01".repeat(16));
  expect(loaded?.identity.keypair.publicKey).toEqual(keys.keypair.publicKey);
  expect(loaded?.name).toBe("Guest");
  expect(loaded?.shared).toEqual(shared(1));
  expect(loaded?.sealed.kind).toBe("wrapped-v1");
  if (loaded?.sealed.kind !== "wrapped-v1") throw new Error("expected wrapped key");
  expect(loaded.sealed.key.extractable).toBe(false);
  await expect(crypto.subtle.exportKey("raw", loaded.sealed.key)).rejects.toThrow();
  const saved = db.stores.get("anonymous")!.get("01".repeat(16)) as NonNullable<typeof loaded>;
  if (saved.sealed.kind !== "wrapped-v1") throw new Error("expected wrapped key");
  saved.sealed.privateKey[0]! ^= 1;
  await expect(loadAnonymousShare("01".repeat(16))).rejects.toThrow();
});

test("atomically bounds shares, allows replacement at capacity and frees space on removal", async () => {
  const db = storage();
  const keys = await generateSealedKeypair();
  for (let n = 0; n < anonymousShareLimit; n++) await saveAnonymousShare(shared(n), "Guest", keys);
  await expect(saveAnonymousShare(shared(64), "Guest", keys)).rejects.toThrow();
  expect(await anonymousShares()).toHaveLength(anonymousShareLimit);
  await saveAnonymousShare(shared(1), "Renamed", keys);
  expect((await loadAnonymousShare("01".repeat(16)))?.name).toBe("Renamed");
  await removeAnonymousShare("01".repeat(16));
  expect(await loadAnonymousShare("01".repeat(16))).toBeUndefined();
  await saveAnonymousShare(shared(64), "Guest", keys);
  db.abort();
  await expect(removeAnonymousShare("40".repeat(16))).rejects.toThrow();
  expect(db.stores.get("anonymous")?.size).toBe(anonymousShareLimit);
});
