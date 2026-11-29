import { describe, expect, test } from "vitest";
import vectors from "../../../testdata/vectors/refs/refs.json";
import { formatRef, parseRefs, type RefName, refSearchable, refTitle } from "./refs.ts";

type Want = {
  literal?: string;
  tag?: string;
  attrs?: Record<string, string>;
  unsupported?: boolean;
};

describe("parse vectors", () => {
  for (const c of vectors.parse) {
    test(c.name, () => {
      const got = parseRefs(c.text);
      expect(got.map((p) => p.source).join("")).toBe(c.text);
      expect(
        got.map(
          (p): Want =>
            p.tag
              ? {
                  tag: p.tag.name,
                  attrs: { ...p.tag.attrs },
                  ...(p.tag.uri ? {} : { unsupported: true }),
                }
              : { literal: p.source },
        ),
      ).toEqual(c.parts);
    });
  }
});

describe("format vectors", () => {
  for (const c of vectors.format) {
    test(c.name, () => {
      const got = formatRef(c.tag as RefName, c.attrs);
      expect(got).toBe(c.out);
      if (got) {
        const [p] = parseRefs(got);
        expect(p?.tag && formatRef(p.tag.name, p.tag.attrs)).toBe(got);
      }
    });
  }
});

describe("projection vectors", () => {
  for (const c of vectors.projections) {
    test(c.name, () => {
      expect(refTitle(c.text)).toBe(c.title);
      expect(refSearchable(c.text)).toBe(c.search);
    });
  }
});

test("a lone surrogate is never read in a tag nor written in one", () => {
  const uri = `vandra://networks/${"a".repeat(52)}/nodes/${"a".repeat(26)}`;
  const text = `<vandra-ref uri="${uri}" title="a\uD800"/>`;
  expect(parseRefs(text)).toEqual([{ source: text }]);
  expect(formatRef("ref", { uri, title: "a\uD800b" })).toBe(
    `<vandra-ref uri="${uri}" title="ab"/>`,
  );
});
