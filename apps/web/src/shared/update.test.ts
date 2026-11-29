import { describe, expect, it } from "vitest";
import { checker, entryOf } from "./update.ts";

const page = (entry: string) =>
  `<!doctype html><html><head><script type="module" crossorigin src="${entry}"></script>` +
  `<link rel="stylesheet" crossorigin href="/assets/index-c.css"></head><body></body></html>`;

describe("entryOf", () => {
  it("names the build by its module script", () => {
    expect(entryOf(page("/assets/index-a.js"))).toBe("/assets/index-a.js");
    expect(entryOf("<p>not a page</p>")).toBeUndefined();
  });
});

describe("checker", () => {
  const host = (pages: (() => string)[], settled: boolean[]) => {
    let reloads = 0;
    const check = checker({
      current: "/assets/index-a.js",
      fetchPage: async () => pages.shift()!(),
      settled: () => settled.shift() ?? true,
      reload: () => reloads++,
    });
    return { check, reloads: () => reloads };
  };

  it("leaves the build the Node still serves", async () => {
    const h = host([() => page("/assets/index-a.js")], []);
    await h.check();
    expect(h.reloads()).toBe(0);
  });

  it("waits for a settled page to load a newer build", async () => {
    const h = host([() => page("/assets/index-b.js")], [false, true]);
    await h.check();
    expect(h.reloads()).toBe(0);
    await h.check();
    expect(h.reloads()).toBe(1);
  });

  it("ignores a Node it cannot reach", async () => {
    const h = host(
      [
        () => {
          throw new Error("restarting");
        },
      ],
      [],
    );
    await h.check();
    expect(h.reloads()).toBe(0);
  });
});
