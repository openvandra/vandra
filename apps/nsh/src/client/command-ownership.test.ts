import { create } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import { PastSessionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { hex } from "./outbox.ts";
import { machine, paired, resumed } from "./resume-machines.ts";
import { toldOn } from "./told-mirror.ts";

for (const loss of ["forget", "remove", "remove offline"] as const) {
  test(`command details and opened history belong to the old admission after ${loss}`, async () => {
    const a = machine(5, { s: "One" });
    const b = machine(6, { s: "Other" });
    const nodes = [a, b];
    const pair = await paired(nodes);
    const { client, cluster } = pair;
    try {
      const key = hex(a.key);
      const past = create(PastSessionSchema, { id: "past" });
      const id = await client.projectSettings.openPast(past);
      Object.assign(client.network!.node(key)!.remote, {
        command: async () => {
          throw new Uncertain(new Uint8Array(16), "Private operation");
        },
      });
      let shown = client.creation.snapshot;
      const stop = client.creation.watch((snapshot) => {
        shown = snapshot;
      });
      await client.creation.create("/private", "claude", {}).catch(() => {});
      expect(shown.command?.phase).toBe("uncertain");
      const session = shown.session;
      await client.renameSession("s", "Updated").catch(() => {});
      expect(client.snapshot.sessionCommands.get("s")?.phase).toBe("uncertain");
      await resumed(pair);
      expect(client.snapshot.sessionCommands.get("s")?.phase).toBe("uncertain");
      expect(client.projectSettings.opened("past:past")).toBe(id);
      expect(shown.session).toBe(session);
      expect(shown.command?.phase).toBe("uncertain");
      if (loss === "forget") {
        await client.forget();
        await client.restore();
        cluster.connections.at(-1)!.link();
        cluster.connections.at(-1)!.tell();
      } else {
        nodes.shift();
        if (loss === "remove") cluster.roster();
        else await resumed(pair);
        nodes.unshift(a);
        cluster.roster();
        await client.selectNode(key);
      }
      await toldOn();
      expect(client.snapshot.nodeId).toBe(key);
      stop();
      expect([
        shown.command?.phase ?? "",
        shown.session ?? "",
        client.snapshot.sessionCommands.size,
        client.snapshot.sessionCommandActions?.size,
        client.projectSettings.snapshot.commands.size,
        client.projectSettings.opened("past:past") ?? "",
      ]).toEqual(["", "", 0, 0, 0, ""]);
    } finally {
      await client.close();
      cluster.restore();
    }
  });
}
