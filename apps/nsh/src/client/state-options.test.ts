import { create, toBinary } from "@bufbuild/protobuf";
import { State } from "@openvandra/keywire/state";
import { SESSIONS, SessionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { nativeStateOptions } from "./state-options.ts";

test("opening conversations while page and mention mirrors coexist stays within the native budget", async () => {
  const state = await State.open(nativeStateOptions);
  const key = new Uint8Array(32).fill(1);
  const remote = state.node(key);
  try {
    expect(remote.state).not.toBe("connected");
    const pages = Array.from({ length: 18 }, (_, i) => remote.mirror(`synthetic.page.${i}`));
    const turns = remote.mirror("synthetic.turns");
    const queue = remote.mirror("synthetic.queue");
    const live = remote.mirror("synthetic.live");
    expect(turns.size + queue.size + live.size).toBe(0);
    for (const mirror of pages) mirror.close();
    turns.close();
    queue.close();
    live.close();
    const catalog = remote.mirror(SESSIONS, undefined, {
      node: key,
      collection: SESSIONS,
      epoch: new Uint8Array(16).fill(2),
      seq: 1n,
      rows: Array.from({ length: 620 }, (_, i) => ({
        id: `session-${i}`,
        version: BigInt(i + 1),
        deleted: false,
        data: toBinary(
          SessionSchema,
          create(SessionSchema, { id: `session-${i}`, cwd: "/synthetic/project" }),
        ),
      })),
    });
    expect(catalog.size).toBe(620);
    catalog.close();
  } finally {
    await state.close();
  }
});
