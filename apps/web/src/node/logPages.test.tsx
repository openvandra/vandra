// @vitest-environment happy-dom
import type { LogHandler, Remote } from "@openvandra/keywire/state";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { type LogPages, useLog } from "./hooks.ts";
import { holdLog, letGoHeldLogs } from "./logCache.ts";

const epoch = Uint8Array.of(7);
const node = Uint8Array.of(8);
const entries = (...bytes: number[]) => bytes.map((b) => Uint8Array.of(b));
const starts = (entry: Uint8Array) => entry[0] === 1;

afterEach(() => {
  letGoHeldLogs();
  vi.unstubAllGlobals();
});

function Probe({
  client,
  keep,
  capture,
  deferPartial,
}: {
  client: Remote;
  deferPartial: (epoch: Uint8Array) => boolean;
  keep: string | undefined;
  capture: (pages: LogPages) => void;
}) {
  capture(useLog(client, "log", { starts, deferPartial, ...(keep && { keep }) }));
  return null;
}

async function follow(
  readLog: Remote["readLog"],
  keep?: string,
  deferPartial: (epoch: Uint8Array) => boolean = () => true,
) {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  let api!: LogPages;
  let handler!: LogHandler;
  const log = vi.fn((_name: string, received: LogHandler) => {
    handler = received;
    return { close() {} };
  });
  const client = { key: node, log, readLog } as unknown as Remote;
  const root = createRoot(document.createElement("div"));
  const capture = (pages: LogPages) => {
    api = pages;
  };
  await act(async () =>
    root.render(
      <Probe client={client} keep={keep} deferPartial={deferPartial} capture={capture} />,
    ),
  );
  return { view: () => api, handler, log, close: () => act(() => root.unmount()) };
}

it("opens at a whole group within the tail and reads its leading fragment only on demand", async () => {
  const read = vi.fn(async () => ({ offset: 4n, epoch, entries: entries(0, 1, 0) }));
  const f = await follow(read);
  try {
    await act(async () => {
      f.handler.reset?.(7n, epoch);
      f.handler.entries(7n, entries(0, 0, 1, 0, 1, 0), true);
    });
    expect(read).not.toHaveBeenCalled();
    expect(f.view()).toMatchObject({ base: 9n, entries: entries(1, 0, 1, 0) });
    await act(async () => f.view().loadEarlier());
    expect(read).toHaveBeenCalledExactlyOnceWith("log", epoch, 7n, expect.any(Number));
    expect(f.view()).toMatchObject({ base: 5n, entries: entries(1, 0, 0, 0, 1, 0, 1, 0) });
  } finally {
    await f.close();
  }
});

it("opens a cached tail without refetching a long earlier group and keeps pages read before sync", async () => {
  holdLog("cached", { node, collection: "log", epoch, base: 7n, entries: entries(0, 1, 0, 1, 0) });
  const read = vi.fn(async () => ({ offset: 6n, epoch, entries: entries(1) }));
  const f = await follow(read, "cached");
  try {
    expect(read).not.toHaveBeenCalled();
    expect(f.view().base).toBe(8n);
    expect(f.log).toHaveBeenCalledWith(
      "log",
      expect.anything(),
      expect.objectContaining({ from: { epoch, offset: 12n } }),
    );
    await act(async () => f.view().loadEarlier());
    await act(async () => f.handler.entries(12n, entries(0), true));
    expect(f.view()).toMatchObject({ base: 6n, entries: entries(1, 0, 1, 0, 1, 0, 0) });
  } finally {
    await f.close();
  }
});

it("keeps the previous reply with a new prompt even when only one group starts in the tail", async () => {
  const f = await follow(async () => ({ offset: 6n, epoch, entries: entries(1) }));
  try {
    await act(async () => {
      f.handler.reset?.(7n, epoch);
      f.handler.entries(7n, entries(0, 0, 1), true);
    });
    expect(f.view()).toMatchObject({ base: 6n, entries: entries(1, 0, 0, 1) });
  } finally {
    await f.close();
  }
});

it("fills a lone partial group but stops paging when switching conversations", async () => {
  const pending = Promise.withResolvers<Awaited<ReturnType<Remote["readLog"]>>>();
  const read = vi.fn(() => pending.promise);
  const f = await follow(read);
  await act(async () => {
    f.handler.reset?.(2000n, epoch);
    f.handler.entries(2000n, entries(0, 0), true);
  });
  expect(read).toHaveBeenCalledTimes(1);
  await f.close();
  pending.resolve({ offset: 1998n, epoch, entries: entries(0, 0) });
  await pending.promise;
  expect(read).toHaveBeenCalledTimes(1);
});

it("keeps a pending copy's prefix until the replacement log arrives", async () => {
  const f = await follow(
    async () => ({ offset: 6n, epoch, entries: entries(1) }),
    undefined,
    (current) => current[0] !== epoch[0],
  );
  try {
    await act(async () => {
      f.handler.reset?.(7n, epoch);
      f.handler.entries(7n, entries(0, 0, 1, 0, 1, 0), true);
    });
    expect(f.view()).toMatchObject({ base: 6n, entries: entries(1, 0, 0, 1, 0, 1, 0) });
    await act(async () => {
      f.handler.reset?.(7n, Uint8Array.of(8));
      f.handler.entries(7n, entries(0, 0, 1, 0, 1, 0), true);
    });
    expect(f.view()).toMatchObject({ base: 9n, entries: entries(1, 0, 1, 0) });
  } finally {
    await f.close();
  }
});

it("keeps the opening boundary on a failed earlier read and lets the reader retry", async () => {
  const read = vi.fn(async () => ({ offset: 6n, epoch, entries: entries(1) }));
  read.mockRejectedValueOnce(new Error("disconnected"));
  const f = await follow(read);
  try {
    await act(async () => {
      f.handler.reset?.(7n, epoch);
      f.handler.entries(7n, entries(0, 0, 1, 0, 1, 0), true);
    });
    await act(async () => f.view().loadEarlier());
    expect(f.view()).toMatchObject({ base: 9n, entries: entries(1, 0, 1, 0), loading: false });
    await act(async () => f.view().loadEarlier());
    expect(f.view()).toMatchObject({ base: 6n, entries: entries(1, 0, 0, 1, 0, 1, 0) });
  } finally {
    await f.close();
  }
});

it("keeps read entries and reveals the deferred prefix when a later page is empty", async () => {
  const read = vi
    .fn<Remote["readLog"]>()
    .mockResolvedValueOnce({ offset: 5n, epoch, entries: entries(0, 0) })
    .mockResolvedValueOnce({ offset: 5n, epoch, entries: [] });
  const f = await follow(read);
  try {
    await act(async () => {
      f.handler.reset?.(7n, epoch);
      f.handler.entries(7n, entries(0, 0, 1, 0, 1, 0), true);
    });
    expect(f.view()).toMatchObject({ base: 9n, entries: entries(1, 0, 1, 0) });
    await act(async () => f.view().loadEarlier());
    expect(read).toHaveBeenCalledTimes(2);
    expect(f.view()).toMatchObject({
      base: 5n,
      entries: entries(0, 0, 0, 0, 1, 0, 1, 0),
      loading: false,
    });
  } finally {
    await f.close();
  }
});

it("reveals the deferred prefix when the first earlier page is empty", async () => {
  const read = vi.fn<Remote["readLog"]>().mockResolvedValueOnce({ offset: 7n, epoch, entries: [] });
  const f = await follow(read);
  try {
    await act(async () => {
      f.handler.reset?.(7n, epoch);
      f.handler.entries(7n, entries(0, 0, 1, 0, 1, 0), true);
    });
    expect(f.view()).toMatchObject({ base: 9n, entries: entries(1, 0, 1, 0) });
    await act(async () => f.view().loadEarlier());
    expect(read).toHaveBeenCalledTimes(1);
    expect(f.view()).toMatchObject({
      base: 7n,
      entries: entries(0, 0, 1, 0, 1, 0),
      loading: false,
    });
  } finally {
    await f.close();
  }
});
