import { expect, test } from "nsh/test";
import { pathLength, roundedRect, umbrella, wobble } from "./geometry.ts";

test("normalized Canvas strokes cover open cubics and closed outlines", () => {
  expect(pathLength("M0 0 C 0 0 10 0 10 0")).toBe(10);
  expect(pathLength("M0 0 C 0 0 10 0 10 0Z")).toBe(20);
  for (const seed of [11, 23, 37]) {
    const shape = umbrella(seed);
    expect(shape.panels.length).toBe(4);
    expect(pathLength(shape.outline) > 600).toBe(true);
    expect(shape.outline.endsWith("Z")).toBe(true);
  }
  const box = wobble(roundedRect(122, 78, 18), 5, 2.5);
  expect(pathLength(box) > 300 && pathLength(box) < 420).toBe(true);
});
