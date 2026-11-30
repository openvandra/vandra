import { Failure } from "@bowl42/keywire/state";
import { expect, it } from "vitest";
import { FileDownloads } from "./fileDownloads.ts";

const file = { blob: "image/s/shown/t/0", name: "a.bin", mediaType: "", size: 4 };
const sink = { write: async () => {}, close: async () => {}, abort: async () => {} };

it("tells a failed download as the same state each time it is asked", async () => {
  for (const [code, gone] of [
    ["gone", true],
    ["not_found", false],
  ] as const) {
    const downloads = new FileDownloads({
      readBlob: () => Promise.reject(new Failure(code, "no")),
      mirror: () => {
        throw new Error("no prepare");
      },
      command: () => Promise.reject(new Error("no prepare")),
    });
    await downloads.start(file, sink);
    const state = downloads.state(file.blob);
    expect(state).toEqual({ state: "failed", gone });
    expect(downloads.state(file.blob)).toBe(state);
  }
});
