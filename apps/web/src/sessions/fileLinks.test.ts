import { expect, it } from "vitest";
import { fileUrlPath } from "./fileLinks.ts";
import { localLinkPath } from "./localLinkPath.ts";

it("reads a file URL of this machine as the path it names", () => {
  expect(localLinkPath(fileUrlPath("file:///work/src/main%20file.ts") ?? "")).toBe(
    "/work/src/main file.ts",
  );
  expect(localLinkPath(fileUrlPath("file://localhost/work/ok.txt#L3") ?? "")).toBe("/work/ok.txt");
});

it("leaves another host's file URL and other links alone", () => {
  for (const url of ["file://server/share/work", "https://example.com/work", "/work/ok.txt"]) {
    expect(fileUrlPath(url)).toBeUndefined();
  }
});
