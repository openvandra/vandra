// The picture this browser asks of remote pages, chosen here: Auto until
// set otherwise. The Node decides what a page's stream goes at.
export type Quality = "auto" | "save-data" | "sharp";

export const qualities: Quality[] = ["auto", "save-data", "sharp"];

export interface PictureQuality {
  readonly quality: Quality;
  set(quality: Quality): void;
  subscribe(listener: () => void): () => void;
}

const key = "vandra.pictureQuality";

export function pictureQualityOf(store?: Pick<Storage, "getItem" | "setItem">): PictureQuality {
  const saved = store?.getItem(key);
  let quality: Quality = qualities.find((q) => q === saved) ?? "auto";
  const listeners = new Set<() => void>();
  return {
    get quality() {
      return quality;
    },
    set(next) {
      quality = next;
      try {
        store?.setItem(key, next);
      } catch {
        // The choice holds for this page when storage is unavailable.
      }
      for (const l of listeners) l();
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}

export const pictureQuality = pictureQualityOf(globalThis.localStorage);
