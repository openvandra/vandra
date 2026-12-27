import { create, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { SessionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { NativeMentions } from "./mentions.ts";
import { toldMirror, toldOn } from "./told-mirror.ts";

test("mention mirrors retain resource IDs, exclude hidden sessions and close with their Network", async () => {
  const session = (id: string, unlisted: boolean) => ({
    id,
    data: toBinary(SessionSchema, create(SessionSchema, { id, unlisted })),
  });
  const { open, say, mirror } = toldMirror([session("visible", false), session("hidden", true)]);
  const remote = { mirror: open } as Remote;
  const client = new NativeMentions();
  client.attach(async () => [{ id: "resource-id", name: "Synthetic other Node", remote }]);
  await client.open();
  await toldOn();
  expect(client.nodes[0].id).toBe("resource-id");
  expect(client.nodes[0].sessions.map((s) => s.id)).toEqual(["visible"]);
  client.attach();
  say([session("late", false)]);
  await toldOn();
  expect(mirror.closed).toBe(true);
  expect(client.nodes).toEqual([]);
});

test("mentions include all authenticated Nodes and sessions beyond old truncation thresholds", async () => {
  let closed = 0;
  const rows = Array.from({ length: 120 }, (_, i) => ({
    id: `session-${i}`,
    data: toBinary(SessionSchema, create(SessionSchema, { id: `session-${i}` })),
  }));
  const remote = {
    mirror: (...asked: Parameters<Remote["mirror"]>) => {
      const mirror = toldMirror(rows).open(...asked);
      mirror.close = () => {
        closed++;
      };
      return mirror;
    },
  } as Remote;
  const client = new NativeMentions();
  client.attach(async () =>
    Array.from({ length: 20 }, (_, i) => ({
      id: `node-${i}`,
      name: `Synthetic ${i}`,
      remote,
    })),
  );
  await client.open();
  for (let i = 0; i < 100 && client.nodes.length < 20; i++) await toldOn();
  expect(client.nodes.length).toBe(20);
  expect(client.nodes[19].sessions.length).toBe(120);
  client.close();
  expect(closed).toBe(20);
});
