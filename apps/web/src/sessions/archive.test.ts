import type { CommandOutcome, Mirror, Remote } from "@openvandra/keywire/state";
import { describe, expect, it, vi } from "vitest";
import { archiveDescendants, observeStopped, stopAndArchive } from "./archive.ts";

it("reviews listed descendants through archived parents within the owning Node", () => {
  const parents = new Map([
    ["a/child", "a/root"],
    ["a/hidden", "a/root"],
    ["a/deep", "a/hidden"],
    ["a/root", "a/deep"],
    ["b/child", "b/root"],
  ]);
  const sessions = [...parents.keys()].map((id) => ({
    id,
    row: { id, unlisted: id === "a/hidden" },
  }));
  expect(archiveDescendants("a/root", parents, sessions).map((s) => s.id)).toEqual([
    "a/child",
    "a/deep",
  ]);
  expect(archiveDescendants("a/child", parents, sessions)).toEqual([]);
});

const accepted: CommandOutcome = { accepted: true };
const refused: CommandOutcome = {
  accepted: false,
  code: "refused",
  message: "Node refused this action",
};

function setup() {
  let stopped!: () => void;
  const ready = new Promise<void>((resolve) => {
    stopped = resolve;
  });
  const close = vi.fn();
  const commands = {
    cancelForArchive: vi.fn(async (): Promise<CommandOutcome> => accepted),
    archive: vi.fn(async (): Promise<CommandOutcome> => accepted),
  };
  return { commands, stopped, close, observe: () => ({ ready, close }) };
}

describe("stop and archive", () => {
  it("waits for the Node after the stop ack, then archives and closes observation", async () => {
    const s = setup();
    const result = stopAndArchive(s.commands, s.observe);
    await Promise.resolve();
    expect(s.commands.cancelForArchive).toHaveBeenCalledOnce();
    expect(s.commands.archive).not.toHaveBeenCalled();
    s.stopped();
    expect(await result).toEqual(accepted);
    expect(s.commands.archive).toHaveBeenCalledOnce();
    expect(s.close).toHaveBeenCalledOnce();
  });
  it("returns stop refusal without archiving or waiting", async () => {
    const s = setup();
    s.commands.cancelForArchive.mockResolvedValue(refused);
    expect(await stopAndArchive(s.commands, s.observe)).toEqual(refused);
    expect(s.commands.archive).not.toHaveBeenCalled();
    expect(s.close).toHaveBeenCalledOnce();
  });
  it("returns an archive refusal after the Node reports stopped, even before the ack", async () => {
    const s = setup();
    s.commands.archive.mockResolvedValue(refused);
    const result = stopAndArchive(s.commands, s.observe);
    s.stopped();
    expect(await result).toEqual(refused);
    expect(s.close).toHaveBeenCalledOnce();
  });
  it("archives idle conversations directly", async () => {
    const s = setup();
    expect(await stopAndArchive(s.commands)).toEqual(accepted);
    expect(s.commands.cancelForArchive).not.toHaveBeenCalled();
  });
  it("closes observation on a transport error", async () => {
    const s = setup();
    s.commands.cancelForArchive.mockRejectedValue(new Error("Disconnected"));
    await expect(stopAndArchive(s.commands, s.observe)).rejects.toThrow("Disconnected");
    expect(s.commands.archive).not.toHaveBeenCalled();
    expect(s.close).toHaveBeenCalledOnce();
  });
  it("does not archive after its owning view is disposed", async () => {
    const s = setup();
    const lifetime = new AbortController();
    const result = stopAndArchive(s.commands, s.observe, lifetime.signal);
    lifetime.abort();
    s.stopped();
    await expect(result).rejects.toThrow();
    expect(s.commands.archive).not.toHaveBeenCalled();
    expect(s.close).toHaveBeenCalledOnce();
  });
});

it("gives up and closes observation when the Node never reports idle", async () => {
  vi.useFakeTimers();
  try {
    const s = setup();
    const result = stopAndArchive(s.commands, s.observe);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(await result).toMatchObject({ accepted: false, code: "timeout" });
    expect(s.commands.archive).not.toHaveBeenCalled();
    expect(s.close).toHaveBeenCalledOnce();
    expect(vi.getTimerCount()).toBe(0);
  } finally {
    vi.useRealTimers();
  }
});

it("settles when a session disappears from a synced mirror", async () => {
  let changed!: () => void;
  const mirror = { synced: false, get: vi.fn(() => undefined), close: vi.fn() };
  const client = {
    mirror: (_collection: string, callback: () => void) => {
      changed = callback;
      return mirror as unknown as Mirror;
    },
  } as unknown as Remote;
  const stopped = vi.fn(() => false);
  const observation = observeStopped(
    client,
    "sessions",
    "gone",
    stopped,
    new AbortController().signal,
  );
  let settled = false;
  void observation.ready.then(() => {
    settled = true;
  });
  changed();
  await Promise.resolve();
  expect(settled).toBe(false);
  mirror.synced = true;
  changed();
  await observation.ready;
  expect(settled).toBe(true);
  expect(stopped).not.toHaveBeenCalled();
  observation.close();
  expect(mirror.close).toHaveBeenCalledOnce();
});
