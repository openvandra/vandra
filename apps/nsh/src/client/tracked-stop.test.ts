import { Uncertain } from "@openvandra/keywire/state";
import { API, declared } from "@vandra/app";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./blackhole-remote.ts";
import { DeviceCommands } from "./device-commands.ts";
import { withSignal } from "./timeout.ts";

test("stop waiting for a revoke keeps its exact outcome check and leaves the rename alone", async () => {
  const clock = installFakeClock();
  const bh = createBlackholeRemote();
  const tracker = new DeviceCommands(() => {});
  try {
    const revoke = tracker
      .run(
        "node",
        "device",
        "revoke",
        (sig) => withSignal(bh.remote, sig).command(declared(API.deviceRevoke).name),
        { remote: bh.remote },
      )
      .catch((e) => e);
    const rename = tracker
      .run(
        "node",
        "device",
        "rename",
        (sig) => withSignal(bh.remote, sig).command(declared(API.deviceRename).name),
        { remote: bh.remote },
      )
      .catch((e) => e);
    tracker.stopWaiting?.("node", "device", "revoke");
    expect(bh.pendingCount()).toBe(1);
    expect((await revoke) instanceof Uncertain).toBe(true);
    expect(tracker.get("node", "device", "revoke")?.phase).toBe("uncertain");
    expect(tracker.get("node", "device", "rename")?.phase).toBe("pending");
    bh.setOutcome(bh.calls[0]!.id!, {
      state: "accepted",
      epoch: new Uint8Array([1]),
      digest: new Uint8Array([2]),
      result: new Uint8Array(),
    });
    await tracker.check("node", "device", bh.remote, "revoke");
    expect(bh.outcomeQueries[0]).toEqual(bh.calls[0]!.id);
    expect(tracker.get("node", "device", "revoke")?.phase).toBe("accepted");
    bh.calls[1]!.resolve({ accepted: true });
    await rename;
    expect(bh.pendingCount()).toBe(0);
  } finally {
    clock.restore();
  }
});
