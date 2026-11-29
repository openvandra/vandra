import { expect, test } from "vitest";
import { encodePairData } from "./pairData.ts";

test("omits empty pair fields and encodes UTF-8 JSON", () => {
  const read = (data: Parameters<typeof encodePairData>[0]) =>
    new TextDecoder().decode(encodePairData(data));
  expect(read({ os: "", password: "" })).toBe("{}");
  expect(read({ os: "Linux", password: "秘密" })).toBe('{"os":"Linux","password":"秘密"}');
});

test("rejects passwords whose encoded request exceeds the wire limit", () => {
  expect(encodePairData({ password: "x".repeat(1009) })).toHaveLength(1024);
  expect(() => encodePairData({ password: "x".repeat(1010) })).toThrow();
  expect(() => encodePairData({ password: "é".repeat(505) })).toThrow();
  expect(() => encodePairData({ os: "Linux", password: "x".repeat(1009) })).toThrow();
  expect(() => encodePairData({ password: '"'.repeat(505) })).toThrow();
});
