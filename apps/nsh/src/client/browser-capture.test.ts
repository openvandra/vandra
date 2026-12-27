import { expect, test } from "nsh/test";
import { captureBrowserMedia } from "./browser-capture.ts";

test("browser capture sends bounded generated frames and stops without hardware", async () => {
  let stopped = 0;
  let frames = 0;
  let sent = 0;
  const stop = await captureBrowserMedia(
    {
      start: async () => 7,
      next: async () => (++frames === 1 ? btoa("\0\0") : null),
      stop: async (id) => {
        expect(id).toBe(7);
        stopped++;
      },
    },
    false,
    async (input) => {
      if (input.kind.case === "mediaChunk") {
        expect(input.kind.value.sampleRate).toBe(16000);
        sent++;
      }
    },
    () => {
      throw new Error("Unexpected capture failure");
    },
  );
  await new Promise((resolve) => setTimeout(resolve, 50));
  stop();
  stop();
  expect(sent).toBe(1);
  expect(stopped).toBe(1);
});
test("browser capture rejects oversized frames and propagates permission denial", async () => {
  let stopped = 0;
  let failure = "";
  await captureBrowserMedia(
    {
      start: async () => 1,
      next: async () => "x".repeat(262145),
      stop: async () => {
        stopped++;
      },
    },
    true,
    async () => {
      throw new Error("Must not send");
    },
    (error) => {
      failure = String(error);
    },
  );
  await new Promise((resolve) => setTimeout(resolve, 10));
  expect(failure).toContain("limit");
  expect(stopped).toBe(1);
  await expect(
    captureBrowserMedia(
      {
        start: async () => {
          throw new Error("Permission denied");
        },
        next: async () => null,
        stop: async () => {},
      },
      true,
      async () => {},
      () => {},
    ),
  ).rejects.toThrow("Permission denied");
});
