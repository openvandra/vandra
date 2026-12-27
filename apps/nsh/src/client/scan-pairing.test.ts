import { expect, test } from "nsh/test";
import { scanPairing } from "./scan-pairing.ts";

test("scanning preserves cancel and rejects oversized or unrelated QR content before pairing", async () => {
  expect(await scanPairing({ scan: async () => null })).toBeNull();
  await expect(scanPairing({ scan: async () => "x".repeat(16 * 1024 + 1) })).rejects.toThrow(
    "too long",
  );
  await expect(
    scanPairing({ scan: async () => "https://example.test/unrelated" }),
  ).rejects.toThrow();
  await expect(
    scanPairing({
      scan: async () => {
        throw new Error("Camera denied");
      },
    }),
  ).rejects.toThrow("Camera denied");
});
