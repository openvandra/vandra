import { create } from "@bufbuild/protobuf";
import { GuestSchema, QueuedMessageSchema } from "@vandra/app";
import { afterEach, expect, it } from "vitest";
import { ownsGuest } from "./guestModel.ts";
import {
  beginEdit,
  canSendOriginal,
  currentEdits,
  editKey,
  forgetTranslationEdits,
  subscribeEdits,
  updateEdit,
} from "./translationEdits.ts";

afterEach(forgetTranslationEdits);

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
