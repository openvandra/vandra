import { expect, test } from "vitest";
import { formatToken, newToken } from "./tokens.ts";

// The same vector the Node's tests pin (internal/app/tokens_test.go): a
// token made here is one the Node reads.
test("a token is formatted as the Node reads it", () => {
  const raw = new Uint8Array(40).map((_, i) => (i * 7 + 1) & 0xff);
  expect(formatToken(raw)).toBe(
    "vandra_05NIyzW5TfcRbHNUhiDYIWsH0jOmqaFlj7pEBISdXlmpeVjqLQIbMw0Rp4Y1",
  );
});

test("a new token's id and hash are of the token itself", async () => {
  const { token, id, hash } = await newToken();
  expect(token).toMatch(/^vandra_[0-9A-Za-z]{60}$/);
  expect(id).toMatch(/^[0-9a-f]{16}$/);
  const want = new Uint8Array(
    await crypto.subtle.digest("SHA-256", new TextEncoder().encode(token)),
  );
  expect(hash).toEqual(want);
});
