import type { CommandOutcome } from "@bowl42/keywire/state";
import { describe, expect, it, vi } from "vitest";
import { stopAndArchive } from "./archive.ts";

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
    cancel: vi.fn(async (): Promise<CommandOutcome> => accepted),
    archive: vi.fn(async (): Promise<CommandOutcome> => accepted),
  };
  return { commands, stopped, close, observe: () => ({ ready, close }) };
}

describe("stop and archive", () => {
  it("waits for the Node after the stop ack, then archives and closes observation", async () => {
    const s = setup();
    const result = stopAndArchive(s.commands, s.observe);
    await Promise.resolve();
    expect(s.commands.cancel).toHaveBeenCalledOnce();
    expect(s.commands.archive).not.toHaveBeenCalled();
    s.stopped();
    expect(await result).toEqual(accepted);
    expect(s.commands.archive).toHaveBeenCalledOnce();
    expect(s.close).toHaveBeenCalledOnce();
  });
  it("returns stop refusal without archiving or waiting", async () => {
    const s = setup();
    s.commands.cancel.mockResolvedValue(refused);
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
    expect(s.commands.cancel).not.toHaveBeenCalled();
  });
  it("closes observation on a transport error", async () => {
    const s = setup();
    s.commands.cancel.mockRejectedValue(new Error("Disconnected"));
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
