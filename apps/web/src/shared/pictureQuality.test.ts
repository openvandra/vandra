import { describe, expect, it } from "vitest";
import { pictureQualityOf } from "./pictureQuality.ts";

function memory() {
  const m = new Map<string, string>();
  return {
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
  };
}

describe("pictureQuality", () => {
  it("is Auto until a browser chooses, keeps its choice, and ignores what it does not know", () => {
    const store = memory();
    const first = pictureQualityOf(store);
    expect(first.quality).toBe("auto");
    first.set("save-data");
    expect(pictureQualityOf(store).quality).toBe("save-data");
    store.setItem("vandra.pictureQuality", "ultra");
    expect(pictureQualityOf(store).quality).toBe("auto");
  });
});
