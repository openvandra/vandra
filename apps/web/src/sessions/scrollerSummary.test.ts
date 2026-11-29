import { expect, it } from "vitest";
import { scrollerSummary } from "./scrollerSummary.ts";

it.each([
  [0, 0, 0, undefined],
  [1, 0, 0, "1 queued"],
  [2, 0, 0, "2 queued"],
  [0, 1, 0, "a question waits"],
  [0, 2, 0, "2 questions wait"],
  [0, 0, 1, "a permission request waits"],
  [0, 0, 2, "2 permission requests wait"],
  [2, 1, 2, "2 queued · a question waits · 2 permission requests wait"],
  [0, 2, 1, "2 questions wait · a permission request waits"],
] as const)(
  "summarizes queued=%s questions=%s permissions=%s",
  (queued, questions, permissions, expected) => {
    expect(scrollerSummary(queued, questions, permissions)).toBe(expected);
  },
);
