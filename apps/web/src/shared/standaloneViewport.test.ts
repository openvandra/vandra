import { expect, it } from "vitest";
import { standaloneHeight } from "./standaloneViewport.ts";

it("leaves sizing to the browser while a suspended page has no usable viewport", () => {
  expect(standaloneHeight(800, { height: 0, scale: 1 })).toBeUndefined();
  expect(standaloneHeight(0, { height: 800, scale: 1 })).toBeUndefined();
  expect(standaloneHeight(800, { height: 800, scale: 0 })).toBeUndefined();
});

it("accounts for the keyboard without shrinking the workspace on pinch zoom", () => {
  expect(standaloneHeight(800, null)).toBe(800);
  expect(standaloneHeight(800, { height: 480, scale: 1 })).toBe(480);
  expect(standaloneHeight(800, { height: 410, scale: 2 })).toBe(800);
});
