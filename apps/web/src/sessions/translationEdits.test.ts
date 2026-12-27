import { create } from "@bufbuild/protobuf";
import { GuestSchema, QueuedMessageSchema, SharedSchema } from "@vandra/app";
import { afterEach, expect, it, vi } from "vitest";
import { ownsGuest } from "./guestModel.ts";
import {
  beginEdit,
  canSendOriginal,
  currentEdits,
  editKey,
  editLimitReached,
  forgetSharedEdits,
  forgetTranslationEdits,
  sharedEditNode,
  submitEdit,
  subscribeEdits,
  updateEdit,
} from "./translationEdits.ts";

afterEach(() => {
  forgetTranslationEdits();
  vi.useRealTimers();
});

const failed = create(QueuedMessageSchema, {
  id: 7n,
  text: "original",
  translation: { attempt: "first", failed: true },
});
const key = editKey("alpha", "one", failed.id);

it("keeps a failed steer edit and its revision when it returns to the queue", () => {
  const unsubscribe = subscribeEdits(() => {});
  beginEdit(key, failed);
  updateEdit(currentEdits().get(key)!, { text: "my changes" });
  unsubscribe();
  const queued = create(QueuedMessageSchema, {
    id: failed.id,
    text: "newer version",
    translation: { attempt: "second", held: true },
  });
  beginEdit(editKey("alpha", "one", queued.id), queued);
  expect(currentEdits().get(key)).toMatchObject({ text: "my changes", attempt: "first" });
  expect(currentEdits().get(editKey("beta", "one", queued.id))).toBeUndefined();
  expect(currentEdits().get(editKey("alpha", "two", queued.id))).toBeUndefined();
  expect(currentEdits().get(editKey("alpha", "one", queued.id + 1n))).toBeUndefined();
});

it("keeps an edit during submission and permits cancellation after rejection", () => {
  beginEdit(key, failed);
  const pending = updateEdit(currentEdits().get(key)!, { waiting: true, error: "" })!;
  updateEdit(pending, "cancel");
  expect(currentEdits().get(key)).toBe(pending);
  const rejected = updateEdit(pending, { waiting: false, error: "conflict" })!;
  updateEdit(rejected, "cancel");
  expect(currentEdits().has(key)).toBe(false);
  beginEdit(key, failed);
  updateEdit(pending, "saved");
  expect(currentEdits().has(key)).toBe(true);
});

it("offers an original choice to the author and owner devices only", () => {
  const entry = create(QueuedMessageSchema, { translation: { held: true } });
  const share = Uint8Array.of(1);
  const device = Uint8Array.of(2);
  const own = (guest: typeof entry.guest) => ownsGuest(guest, share, undefined, device);
  expect(canSendOriginal(entry, own)).toBe(false);
  entry.guest = create(GuestSchema, { share, device, anonymous: true });
  expect(canSendOriginal(entry, own)).toBe(true);
  entry.guest.device = Uint8Array.of(3);
  expect(canSendOriginal(entry, own)).toBe(false);
  expect(canSendOriginal(entry)).toBe(true);
});

it("keeps an ordinary edit when a translation arrives and saving fails", async () => {
  const ordinary = create(QueuedMessageSchema, { id: 2n, text: "first" });
  const plain = editKey("alpha", "one", ordinary.id);
  beginEdit(plain, ordinary);
  updateEdit(currentEdits().get(plain)!, { text: "updated" });
  beginEdit(key, failed);
  const save = vi.fn(async () => ({ accepted: false as const, code: "busy", message: "Busy" }));
  await submitEdit(currentEdits().get(plain)!, save);
  expect(save).toHaveBeenCalledExactlyOnceWith("updated");
  expect(currentEdits().get(plain)).toMatchObject({
    text: "updated",
    waiting: false,
    attempt: undefined,
  });
  await submitEdit(currentEdits().get(plain)!, async () => {
    throw new Error("offline");
  });
  expect(currentEdits().get(plain)).toMatchObject({ text: "updated", waiting: false });
  await submitEdit(currentEdits().get(plain)!, async () => ({ accepted: true as const }));
  expect(currentEdits().has(plain)).toBe(false);
  expect(currentEdits().get(key)?.attempt).toBe("first");
});

it("reclaims only unchanged idle entries and refuses a full set of protected edits", () => {
  const keys = Array.from({ length: 34 }, (_, i) => editKey("alpha", "one", BigInt(i)));
  for (const [i, id] of keys.slice(0, 32).entries()) {
    expect(beginEdit(id, failed)).toBe(true);
    const edit = currentEdits().get(id)!;
    if (i === 0) updateEdit(edit, { waiting: true, error: "" });
    else if (i < 31) updateEdit(edit, { text: `changed ${i}` });
  }
  const pending = currentEdits().get(keys[0]!)!;
  expect(beginEdit(keys[32]!, failed)).toBe(true);
  expect(currentEdits().size).toBe(32);
  expect(currentEdits().has(keys[31]!)).toBe(false);
  updateEdit(currentEdits().get(keys[32]!)!, { text: "changed" });
  expect(beginEdit(keys[33]!, failed)).toBe(false);
  expect(editLimitReached(currentEdits())).toBe(true);
  expect(currentEdits().has(keys[33]!)).toBe(false);
  expect(beginEdit(keys[1]!, failed)).toBe(true);
  expect(currentEdits().get(keys[1]!)?.text).toBe("changed 1");
  expect(currentEdits().get(keys[0]!)).toBe(pending);
  updateEdit(pending, { waiting: false, error: "conflict" });
  updateEdit(currentEdits().get(keys[1]!)!, "cancel");
  expect(editLimitReached(currentEdits())).toBe(false);
  expect(beginEdit(keys[33]!, failed)).toBe(true);
});

it("clears only the removed Node and share, including pending edits in other sessions", () => {
  const share = (node: number, id: number) =>
    create(SharedSchema, {
      id: Uint8Array.of(id),
      reach: { nodeKey: Uint8Array.of(node) },
    });
  const removed = share(1, 2);
  const first = editKey(sharedEditNode(removed), "one", failed.id);
  const second = editKey(sharedEditNode(removed), "two", failed.id);
  const otherShare = editKey(sharedEditNode(share(1, 3)), "one", failed.id);
  const otherNode = editKey(sharedEditNode(share(2, 2)), "one", failed.id);
  for (const id of [first, second, otherShare, otherNode, key]) beginEdit(id, failed);
  const pending = updateEdit(currentEdits().get(second)!, { waiting: true, error: "" })!;
  forgetSharedEdits(removed);
  updateEdit(pending, { waiting: false, error: "late" });
  expect([...currentEdits().keys()]).toEqual([otherShare, otherNode, key]);
});

it("expires edits even while the guest conversation is unmounted", () => {
  vi.useFakeTimers();
  const unsubscribe = subscribeEdits(() => {});
  beginEdit(key, failed, BigInt(Date.now() + 1000));
  updateEdit(currentEdits().get(key)!, { text: "private draft" });
  unsubscribe();
  vi.advanceTimersByTime(999);
  expect(currentEdits().get(key)?.text).toBe("private draft");
  vi.advanceTimersByTime(1);
  expect(currentEdits().has(key)).toBe(false);
});
