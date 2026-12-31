import { expect, test } from "nsh/test";
import { Drafts } from "./drafts.ts";

function memory(initial: string | null = null) {
  const kept = { text: initial };
  return {
    kept,
    storage: {
      read: async () => kept.text,
      write: async (value: string) => {
        kept.text = value;
      },
    },
  };
}
const none = new Map<string, File>();

test("a draft is there after a restart, without the files that were not sent", async () => {
  const { storage } = memory();
  const drafts = new Drafts(storage);
  const file = new File(["A"], "a.txt");
  const value = [{ text: "Synthetic " }, { attachment: { id: "file-1", name: "a.txt" } }];
  drafts.keep("node/session", value, new Map([["file-1", file]]));
  expect(drafts.take("node/session")?.files.get("file-1")).toBe(file);
  await drafts.flush();
  const again = new Drafts(storage);
  await again.loaded;
  expect(again.take("node/session")?.value).toEqual([{ text: "Synthetic " }]);
  expect(again.take("other/session")).toBe(undefined);
});

test("a delivered draft goes, but not what was written on since", async () => {
  const drafts = new Drafts();
  drafts.keep("a", [{ text: "one" }], none);
  const delivered = drafts.sending("a");
  drafts.keep("a", [{ text: "one more" }], none);
  delivered();
  expect(drafts.take("a")?.value).toEqual([{ text: "one more" }]);
  drafts.sending("a")();
  expect(drafts.take("a")).toBe(undefined);
});

test("what is written while drafts load wins over what was stored", async () => {
  const { storage } = memory(
    JSON.stringify([
      { key: "a", ms: 1, value: [{ text: "old" }] },
      { key: "b", ms: 1, value: [{ text: "kept" }] },
    ]),
  );
  const drafts = new Drafts(storage);
  drafts.keep("a", [], none);
  await drafts.loaded;
  expect(drafts.take("a")).toBe(undefined);
  expect(drafts.take("b")?.value).toEqual([{ text: "kept" }]);
});

test("drafts are bounded in number and in bytes, the oldest going first", async () => {
  const { kept, storage } = memory();
  const drafts = new Drafts(storage);
  for (let n = 0; n < 70; n++) drafts.keep(`k${n}`, [{ text: "x".repeat(8 * 1024) }], none);
  expect(drafts.take("k5")).toBe(undefined);
  expect(!!drafts.take("k6")).toBe(true);
  await drafts.flush();
  expect(kept.text!.length <= 256 * 1024).toBe(true);
  expect(kept.text!.includes('"k69"')).toBe(true);
  expect(kept.text!.includes('"k6"')).toBe(false);
});

test("a malformed stored draft never reaches the composer, and forgetting clears them all", async () => {
  const { kept, storage } = memory(
    JSON.stringify([
      { key: "bad", ms: 1, value: [{ mention: { id: 1 } }] },
      { key: "file", ms: 1, value: [{ attachment: { id: "file-1", name: "a" } }] },
      { key: "good", ms: 1, value: [{ text: "kept" }] },
    ]),
  );
  const drafts = new Drafts(storage);
  await drafts.loaded;
  expect(drafts.take("bad")).toBe(undefined);
  expect(drafts.take("file")).toBe(undefined);
  expect(!!drafts.take("good")).toBe(true);
  await drafts.clear();
  expect(kept.text).toBe("[]");
});

test("writing on without a stop is stored all the same", async () => {
  const { kept, storage } = memory();
  let now = 0;
  const drafts = new Drafts(storage, () => now);
  for (let n = 0; n < 10; n++) {
    drafts.keep("a", [{ text: `word ${n}` }], none);
    now += 500;
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  expect(kept.text ?? "").toContain("word");
});

test("a delivered draft is off the device at once", async () => {
  const { kept, storage } = memory();
  const drafts = new Drafts(storage);
  drafts.keep("a", [{ text: "sent" }], none);
  await drafts.flush();
  expect(kept.text ?? "").toContain("sent");
  drafts.sending("a")();
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(kept.text).toBe("[]");
});

test("a draft changed while it is sent stays, though it says what was sent", async () => {
  const drafts = new Drafts();
  const file = new File(["A"], "a.jpg");
  const both = [{ text: "one" }, { attachment: { id: "file-1", name: "a.jpg" } }];
  const sending = () => {
    drafts.keep("a", both, new Map([["file-1", file]]));
    return drafts.sending("a");
  };
  // Its box saying the same again is no change.
  let delivered = sending();
  drafts.keep("a", [...both], new Map([["file-1", file]]));
  delivered();
  expect(drafts.take("a")).toBe(undefined);
  // The file is taken off.
  delivered = sending();
  drafts.keep("a", [{ text: "one" }], none);
  delivered();
  expect(drafts.take("a")?.value).toEqual([{ text: "one" }]);
  // Another file of the same name takes its place.
  delivered = sending();
  drafts.keep("a", both, new Map([["file-1", new File(["B"], "a.jpg")]]));
  delivered();
  const replaced = drafts.take("a")?.files.get("file-1") as File;
  expect(await replaced.text()).toBe("B");
  // Files dropped to keep memory bounded are no change of the user's.
  delivered = sending();
  for (const key of ["b", "c", "d", "e"]) drafts.keep(key, both, new Map([["file-1", file]]));
  delivered();
  expect(drafts.take("a")).toBe(undefined);
});

test("as many drafts as are kept are stored well within what quitting allows", async () => {
  let text = "";
  const drafts = new Drafts({
    read: async () => null,
    write: async (value) => {
      text = value;
    },
  });
  await drafts.loaded;
  for (let i = 0; i < 64; i++)
    drafts.keep(`one/laptop/${i}`, [{ text: "\u4f60".repeat(1300) }], new Map());
  await drafts.flush();
  drafts.keep("one/laptop/last", [{ text: "Written last" }], new Map());
  const from = performance.now();
  await drafts.flush();
  const took = performance.now() - from;
  console.log(`stored ${new TextEncoder().encode(text).length} bytes in ${took.toFixed(1)} ms`);
  expect(text).toContain("Written last");
  expect(new TextEncoder().encode(text).length > 240 * 1024).toBe(true);
  // nsh stops waiting at 200 ms.
  expect(took < 100).toBe(true);
});

test("revocation preserves other Networks across a failed read and retry", async () => {
  const { kept, storage } = memory(
    JSON.stringify([
      { key: "a/node/session", ms: 1, value: [{ text: "gone" }] },
      { key: "ab/node/session", ms: 2, value: [{ text: "saved" }] },
    ]),
  );
  const original = kept.text;
  let locked = true;
  const drafts = new Drafts({
    ...storage,
    read: async () => {
      if (locked) throw new Error("Storage locked");
      return kept.text;
    },
  });
  drafts.keep("a/new", [{ text: "local" }], none);
  await expect(drafts.clearNetwork("a")).rejects.toThrow("Cannot preserve unread drafts");
  expect(drafts.take("a/new")).toBe(undefined);
  expect(kept.text).toBe(original);
  locked = false;
  await drafts.flush();
  const again = new Drafts(storage);
  await again.loaded;
  expect(again.take("a/node/session")).toBe(undefined);
  expect(again.take("ab/node/session")?.value).toEqual([{ text: "saved" }]);
  await again.clearNetwork("ab");
  expect(kept.text).toBe("[]");
});
