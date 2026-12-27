import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { State } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { SyntheticNetwork } from "../synthetic-network.ts";
import { NativeClient } from "./client.ts";
import { toldOn } from "./told-mirror.ts";

for (const reason of ["forgotten", "revoked", "expired"] as const) {
  test(`settings disappear synchronously when access is ${reason}, before teardown settles`, async () => {
    const originalState = State.open;
    const originalDevice = KeptDevice.open;
    const net = new SyntheticNetwork([{ sessions: 6, projects: 1, running: 0 }]);
    net.install(State, KeptDevice);
    const open = KeptDevice.open;
    let change = (_status: { standing: "ok" | "revoked" | "expired" }) => {};
    Object.assign(KeptDevice, {
      open: async (...args: Parameters<typeof open>) => {
        const device = await open(...args);
        return Object.assign(device!, {
          watch: (listener: typeof change) => {
            change = listener;
            listener({ standing: "ok" });
            return () => {};
          },
        });
      },
    });
    const client = new NativeClient(memoryDeviceStore());
    try {
      await client.restore();
      client.watchUsage(true);
      for (let i = 0; i < 60 && client.snapshot.hours?.length !== 6; i++) await toldOn();
      expect(client.snapshot.hours).toHaveLength(6);
      expect(client.snapshot.agents.length).toBeGreaterThan(0);
      const forgotten = reason === "forgotten" ? client.forget() : change({ standing: reason });
      const atLoss = client.snapshot;
      await forgotten;
      await toldOn();
      expect(atLoss.agents).toHaveLength(0);
      expect(atLoss.hours).toBeUndefined();
      expect(client.snapshot.agents).toHaveLength(0);
      expect(client.snapshot.hours).toBeUndefined();
      expect(client.snapshot.phase).toBe("unpaired");
    } finally {
      await client.close();
      Object.assign(State, { open: originalState });
      Object.assign(KeptDevice, { open: originalDevice });
    }
  });
}
