import type { ReadBlobOptions } from "@openvandra/keywire/state";
import { expect, test, vi } from "vitest";
import { ImageCache } from "./imageCache.ts";

const image = (blob: string) => ({ blob, mediaType: "image/png", size: 3, width: 1, height: 1 });

function fakeClient(fail = new Set<string>()) {
  const reads: string[] = [];
  return {
    reads,
    readBlob: (name: string) => {
      reads.push(name);
      return fail.has(name)
        ? Promise.reject(new Error("not_found"))
        : Promise.resolve(new Uint8Array([1, 2, 3]));
    },
  };
}

test("reads an image once", async () => {
  const client = fakeClient();
  const cache = new ImageCache(client);
  const a = await cache.url(image("a"));
  expect(await cache.url(image("a"))).toBe(a);
  expect(client.reads).toEqual(["a"]);
});

test("tries a failed image again", async () => {
  const fail = new Set(["a"]);
  const client = fakeClient(fail);
  const cache = new ImageCache(client);
  await expect(cache.url(image("a"))).rejects.toThrow();
  fail.clear();
  await expect(cache.url(image("a"))).resolves.toMatch(/^blob:/);
  expect(client.reads).toEqual(["a", "a"]);
});

test("lets go of the least lately used beyond its bound", async () => {
  const revoke = vi.spyOn(URL, "revokeObjectURL");
  const client = fakeClient();
  const cache = new ImageCache(client);
  const first = await cache.url(image("0"));
  for (let i = 1; i < 64; i++) await cache.url(image(String(i)));
  await cache.url(image("0")); // now the latest
  await cache.url(image("64"));
  await Promise.resolve();
  expect(revoke).toHaveBeenCalledTimes(1);
  expect(revoke).not.toHaveBeenCalledWith(first);
  await cache.url(image("1"));
  expect(client.reads.filter((r) => r === "1")).toHaveLength(2);
  revoke.mockRestore();
});

test("closing a guest view releases images that finish loading after it closes", async () => {
  const revoke = vi.spyOn(URL, "revokeObjectURL");
  const read = Promise.withResolvers<Uint8Array>();
  const cache = new ImageCache({ readBlob: () => read.promise });
  const url = cache.url(image("pending"));
  cache.close();
  read.resolve(new Uint8Array([1, 2, 3]));
  const loaded = await url;
  await Promise.resolve();
  expect(revoke).toHaveBeenCalledWith(loaded);
  expect(cache.has(image("pending"))).toBe(false);
  revoke.mockRestore();
});

test("holds an image read to fit apart from the image whole", async () => {
  const fits: (string | undefined)[] = [];
  const cache = new ImageCache({
    readBlob: (_name: string, opts?: ReadBlobOptions) => {
      fits.push(opts?.variant ? new TextDecoder().decode(opts.variant) : undefined);
      return Promise.resolve(new Uint8Array([0xff, 0xd8, 0]));
    },
  });
  const small = await cache.url(image("a"), 512);
  expect(await cache.url(image("a"))).not.toBe(small);
  expect(await cache.url(image("a"), 512)).toBe(small);
  expect(fits).toEqual(["512", undefined]);
  expect(cache.has(image("b"), 512)).toBe(false);
});

test("keeps every image still shown, however many, and lets go of them once not", async () => {
  const revoke = vi.spyOn(URL, "revokeObjectURL");
  const client = fakeClient();
  const cache = new ImageCache(client);
  const shown = Array.from({ length: 70 }, (_, i) => cache.show(image(String(i))));
  for (let i = 0; i < 70; i++) await cache.url(image(String(i)));
  await Promise.resolve();
  expect(revoke).not.toHaveBeenCalled();
  for (const done of shown) done();
  await cache.url(image("next"));
  await Promise.resolve();
  expect(revoke).toHaveBeenCalledTimes(70 + 1 - 64);
  // The newest of those once shown is still held, read once.
  await cache.url(image("69"));
  expect(client.reads.filter((r) => r === "69")).toHaveLength(1);
  revoke.mockRestore();
});
