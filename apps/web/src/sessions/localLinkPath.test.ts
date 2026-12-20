import { expect, it } from "vitest";
import { localLinkPath, localPathKind, normalizeNodePath } from "./localLinkPath.ts";

it("copies a bundle path as a filesystem path, including escaped characters", () => {
  expect(localLinkPath("/work/dist/My%20App%231.app")).toBe("/work/dist/My App#1.app");
});

it("strips trailing separators on directory links while keeping root paths", () => {
  expect(localLinkPath("/work/src/")).toBe("/work/src");
  expect(normalizeNodePath("/work/src///")).toBe("/work/src");
  expect(normalizeNodePath("/")).toBe("/");
  expect(normalizeNodePath("C:\\")).toBe("C:\\");
});

it("copies the path a line link names, not its line", () => {
  expect(localLinkPath("/work/src/main.ts#L42")).toBe("/work/src/main.ts");
  expect(localLinkPath("/work/src/main.ts?plain=1")).toBe("/work/src/main.ts");
  expect(localLinkPath("/work/src/main.ts:42")).toBe("/work/src/main.ts");
  expect(localLinkPath("/work/src/main.ts:42:7")).toBe("/work/src/main.ts");
});

it("leaves web addresses and in-page links alone", () => {
  for (const href of [
    "https://example.com/work",
    "//example.com/work",
    "/\\example.com",
    "#work",
  ]) {
    expect(localLinkPath(href)).toBeUndefined();
  }
});

it("takes a path for an app, a folder or a file by its last part", () => {
  expect(localPathKind("/work/dist/My App.app")).toBe("app");
  expect(localPathKind("/work/dist/")).toBe("folder");
  expect(localPathKind("/work/dist")).toBe("folder");
  expect(localPathKind("/work/dist/main.ts")).toBe("file");
});
