import { create } from "@bufbuild/protobuf";
import { FoundFileSchema } from "@vandra/app";
import { expect, test } from "vitest";
import { fileItem, latestQuery } from "./fileSuggestions.ts";

test("maps file paths and copies highlights without moving their indices", () => {
  const top = create(FoundFileSchema, { path: "notes.txt", highlight: [0, 2] });
  const nested = create(FoundFileSchema, { path: "src/lib/file.ts", highlight: [0, 8, 10] });
  expect(fileItem(top)).toEqual({
    id: "notes.txt",
    label: "notes.txt",
    detail: "",
    highlight: [0, 2],
  });
  expect(fileItem(nested)).toEqual({
    id: "src/lib/file.ts",
    label: "src/lib/file.ts",
    detail: "src/lib",
    highlight: [0, 8, 10],
  });
  expect(fileItem(nested).highlight).not.toBe(nested.highlight);
});

test("drops stale answers and keeps only the latest query, including an empty query", () => {
  const latest = latestQuery();
  const first = latest.next("a");
  const second = latest.next("ab");
  expect(first()).toBe(false);
  expect(second()).toBe(true);
  const repeated = latest.next("a");
  expect(first()).toBe(false);
  expect(second()).toBe(false);
  expect(repeated()).toBe(true);
  expect(latest.next("")()).toBe(true);
});

test("drops answers after close, even when the same query reopens", () => {
  const latest = latestQuery();
  const answer = latest.next("a");
  const closed = latest.next(null);
  expect(answer()).toBe(false);
  expect(closed()).toBe(false);
  const reopened = latest.next("a");
  expect(answer()).toBe(false);
  expect(reopened()).toBe(true);
});
