import { Failure, type Remote } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { CollectionStore } from "./collection-store.ts";
import { toldMirror, toldOn } from "./told-mirror.ts";

test("a settings reset keeps values until a complete removal or terminal access denial", async () => {
  const row = { id: "one", data: new Uint8Array([42]) };
  const source = toldMirror([row]);
  const store = new CollectionStore(
    { mirror: source.open } as unknown as Remote,
    "preferences",
    (bytes) => bytes[0],
    undefined,
    undefined,
    undefined,
    undefined,
    true,
  );
  try {
    await toldOn();
    expect(store.get(row.id)).toBe(42);
    source.mirror.synced = false;
    source.say([], [row.id]);
    await toldOn();
    const offline = store.get(row.id);
    source.mirror.synced = true;
    source.say([]);
    await toldOn();
    expect(store.get(row.id)).toBeUndefined();
    source.say([row]);
    await toldOn();
    expect(store.get(row.id)).toBe(42);
    Object.assign(source.mirror, { error: new Failure("forbidden", "Access ended") });
    store.checkAccess?.();
    expect(offline).toBe(42);
    expect(store.get(row.id)).toBeUndefined();
  } finally {
    store.close();
  }
});
