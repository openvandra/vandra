import { Failure } from "@openvandra/keywire/state";
import { expect, it } from "vitest";
import { FileDownloads } from "./fileDownloads.ts";
import type { PrepareClient } from "./filePrepare.ts";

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

it("lets go of a download stopped while the Node is yet to take its prepare", async () => {
  let asked!: () => void;
  const commanded = new Promise<void>((r) => {
    asked = r;
  });
  const downloads = new FileDownloads({
    readBlob: () => Promise.reject(new Failure("unprepared", "not yet")),
    mirror: () =>
      ({ synced: true, get: () => undefined, close: async () => {} }) as unknown as ReturnType<
        PrepareClient["mirror"]
      >,
    // The Node never answers.
    command: () => {
      asked();
      return new Promise(() => {});
    },
  });
  const held = { aborted: false };
  const started = downloads.start(file, {
    ...sink,
    abort: async () => {
      held.aborted = true;
    },
  });
  await commanded;
  expect(downloads.state(file.blob)).toMatchObject({ state: "preparing" });
  downloads.cancel(file.blob);
  await started;
  expect(held.aborted).toBe(true);
  expect(downloads.state(file.blob)).toEqual({ state: "idle" });
  expect(downloads.full()).toBe(false);
});

it("reports destination failures and releases the download slot", async () => {
  const downloads = new FileDownloads({
    readBlob: () => {
      throw new Error("must not read");
    },
    mirror: () => {
      throw new Error("must not prepare");
    },
    command: () => {
      throw new Error("must not prepare");
    },
  });
  await downloads.start(file, Promise.reject(new Error("disk full")));
  expect(downloads.state(file.blob)).toEqual({ state: "failed", gone: false });
  expect(downloads.full()).toBe(false);
});
