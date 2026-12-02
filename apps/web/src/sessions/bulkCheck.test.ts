import type { Remote } from "@bowl42/keywire/state";
import { create, toBinary } from "@bufbuild/protobuf";
import { UpdateSchema } from "@vandra/app";
import { describe, expect, it, vi } from "vitest";
import type { NodeClient } from "../node/nodes.ts";
import { bulkCheck, type CheckAnswer } from "./bulkCheck.ts";

const machine = (key: string, query: Remote["query"], state = "connected") =>
  ({ entry: { key, state }, client: { query } }) as NodeClient;

const release = create(UpdateSchema, { version: "1.0.0", available: "1.1.0" });
const wire = toBinary(UpdateSchema, release);

describe("bulkCheck", () => {
  it("fans out to connected machines and collects their answers independently", async () => {
    let finish!: (data: Uint8Array) => void;
    const slow = vi.fn(
      () =>
        new Promise<Uint8Array>((resolve) => {
          finish = resolve;
        }),
    );
    const fast = vi.fn().mockResolvedValue(wire);
    const offline = vi.fn();
    const answers = new Map<string, CheckAnswer>();
    const pending = bulkCheck(
      [machine("slow", slow), machine("fast", fast), machine("offline", offline, "disconnected")],
      (key, answer) => answers.set(key, answer),
    );
    expect(slow).toHaveBeenCalledWith("update.check", expect.any(Uint8Array));
    expect(fast).toHaveBeenCalledWith("update.check", expect.any(Uint8Array));
    expect(offline).not.toHaveBeenCalled();
    await vi.waitFor(() => expect(answers.get("fast")).toEqual({ update: release }));
    expect(answers.has("slow")).toBe(false);
    finish(wire);
    await pending;
    expect(answers.get("slow")).toEqual({ update: release });
  });

  it("collects refusals and lost connections without losing successful checks", async () => {
    const answers = new Map<string, CheckAnswer>();
    await bulkCheck(
      [
        machine("ok", vi.fn().mockResolvedValue(wire)),
        machine("failed", vi.fn().mockRejectedValue(new Error("release unavailable"))),
        machine("unreachable", vi.fn().mockRejectedValue(new Error("disconnected"))),
      ],
      (key, answer) => answers.set(key, answer),
    );
    expect(answers.get("ok")).toEqual({ update: release });
    expect(answers.get("failed")).toEqual({
      error: expect.stringContaining("release unavailable"),
    });
    expect(answers.get("unreachable")).toEqual({ error: expect.stringContaining("disconnected") });
  });
});
