import { create, toBinary } from "@bufbuild/protobuf";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { UpdateSchema } from "@vandra/app";
import { describe, expect, it, vi } from "vitest";
import type { NodeClient } from "../node/nodes.ts";
import { bulkCheck, bulkRefreshAgents, type CheckAnswer } from "./bulkCheck.ts";

const machine = (key: string, command: Remote["command"], state = "connected") =>
  ({ entry: { key, state }, client: { command } }) as NodeClient;

const release = create(UpdateSchema, { version: "1.0.0", available: "1.1.0" });
const wire = toBinary(UpdateSchema, release);
const ok: CommandOutcome = { accepted: true, result: wire };

describe("bulkCheck", () => {
  it("fans out to connected machines and collects their answers independently", async () => {
    let finish!: (data: CommandOutcome) => void;
    const slow = vi.fn(
      () =>
        new Promise<CommandOutcome>((resolve) => {
          finish = resolve;
        }),
    );
    const fast = vi.fn().mockResolvedValue(ok);
    const offline = vi.fn();
    const answers = new Map<string, CheckAnswer>();
    const pending = bulkCheck(
      [machine("slow", slow), machine("fast", fast), machine("offline", offline, "disconnected")],
      (key, answer) => answers.set(key, answer),
    );
    expect(slow).toHaveBeenCalledWith("node.checkUpdate", expect.any(Uint8Array), {
      signal: expect.any(AbortSignal),
    });
    expect(fast).toHaveBeenCalledWith("node.checkUpdate", expect.any(Uint8Array), {
      signal: expect.any(AbortSignal),
    });
    expect(offline).not.toHaveBeenCalled();
    await vi.waitFor(() => expect(answers.get("fast")).toEqual({ update: release }));
    expect(answers.has("slow")).toBe(false);
    finish(ok);
    await pending;
    expect(answers.get("slow")).toEqual({ update: release });
  });

  it("collects refusals and lost connections without losing successful checks", async () => {
    const answers = new Map<string, CheckAnswer>();
    await bulkCheck(
      [
        machine("ok", vi.fn().mockResolvedValue(ok)),
        machine(
          "failed",
          vi.fn().mockResolvedValue({
            accepted: false,
            code: "unavailable",
            message: "release unavailable",
          }),
        ),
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

  it("has every connected machine look for agent releases, a refusal kept apart", async () => {
    const refused = new Map<string, string>();
    const ok = vi.fn().mockResolvedValue({ accepted: true, result: new Uint8Array() });
    const offline = vi.fn();
    await bulkRefreshAgents(
      [
        machine("ok", ok),
        machine("busy", vi.fn().mockResolvedValue({ accepted: false, code: "busy", message: "" })),
        machine("offline", offline, "disconnected"),
      ],
      (key, why) => refused.set(key, why),
    );
    expect(ok).toHaveBeenCalledWith("agent.refresh", expect.any(Uint8Array), {
      signal: expect.any(AbortSignal),
    });
    expect(offline).not.toHaveBeenCalled();
    expect([...refused]).toEqual([["busy", "busy"]]);
  });
});

it("bounds disconnected checks and refreshes without dropping successful answers", async () => {
  const abort = new AbortController();
  const deadline = vi.spyOn(AbortSignal, "timeout").mockReturnValue(abort.signal);
  const disconnected: Remote["command"] = (_name, _payload, options) =>
    new Promise((_resolve, reject) => {
      options?.signal?.addEventListener("abort", () => reject(options.signal?.reason), {
        once: true,
      });
    });
  try {
    const nodes = [machine("lost", disconnected), machine("ok", vi.fn().mockResolvedValue(ok))];
    const answers = new Map<string, CheckAnswer>();
    const refused = new Map<string, string>();
    const pending = Promise.all([
      bulkCheck(nodes, (key, answer) => answers.set(key, answer)),
      bulkRefreshAgents(nodes, (key, why) => refused.set(key, why)),
    ]);
    await vi.waitFor(() => expect(answers.get("ok")).toEqual({ update: release }));
    abort.abort(new DOMException("Check timed out", "TimeoutError"));
    await pending;
    expect(answers.get("ok")).toEqual({ update: release });
    expect(answers.get("lost")).toEqual({ error: expect.stringContaining("Check timed out") });
    expect(refused.get("lost")).toContain("Check timed out");
    expect(deadline).toHaveBeenCalledWith(30_000);
  } finally {
    deadline.mockRestore();
  }
});
