import { afterEach, expect, test, vi } from "vitest";
import { FaviconCache } from "./faviconCache.ts";

afterEach(() => vi.useRealTimers());

const svg = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>');
const png = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

function fakeClient(sites: Record<string, Uint8Array>) {
  const reads: string[] = [];
  return {
    reads,
    readBlob: (name: string) => {
      reads.push(name);
      const icon = sites[name.replace(/^favicon\//, "")];
      return icon ? Promise.resolve(icon) : Promise.reject(new Error("not_found"));
    },
  };
}

test("asks the Node for a site's icon once, and shows only pictures", async () => {
  const client = fakeClient({ "a.com": png, "b.com": svg });
  const cache = new FaviconCache(client);
  const a = await cache.icon("a.com");
  expect(a).toMatch(/^data:image\/png;base64,/);
  expect(await cache.icon("a.com")).toBe(a);
  expect(await cache.icon("b.com")).toBeUndefined();
  expect(client.reads).toEqual(["favicon/a.com", "favicon/b.com"]);
});

test("asks again for a site without an icon only a while later", async () => {
  vi.useFakeTimers();
  const sites: Record<string, Uint8Array> = {};
  const client = fakeClient(sites);
  const cache = new FaviconCache(client);
  expect(await cache.icon("a.com")).toBeUndefined();
  sites["a.com"] = png;
  expect(await cache.icon("a.com")).toBeUndefined();
  await vi.advanceTimersByTimeAsync(5 * 60 * 1000);
  expect(await cache.icon("a.com")).toMatch(/^data:image\/png/);
  expect(client.reads).toHaveLength(2);
});
