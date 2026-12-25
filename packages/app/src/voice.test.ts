import { create, toBinary } from "@bufbuild/protobuf";
import type { Channel, Remote } from "@openvandra/keywire/state";
import { expect, test } from "vitest";
import { DictationSchema } from "./gen/vandra/app/v1/voice_pb.ts";
import { openDictation } from "./voice.ts";

test("a take ends with an empty message and reads on to the last words", async () => {
  const sent: Uint8Array[] = [];
  const replies: (Uint8Array | null)[] = [
    toBinary(DictationSchema, create(DictationSchema, { text: "Rename the helper" })),
    null,
  ];
  let closed = false;
  const channel: Channel = {
    send: async (data) => {
      sent.push(data);
    },
    recv: async () => replies.shift() ?? null,
    close: async () => {
      closed = true;
    },
    abandon: () => {},
  };
  const client = { openChannel: async () => channel } as unknown as Remote;
  const take = await openDictation(client);
  await take.send(new Uint8Array([1, 2]));
  await take.end();
  expect(sent.map((d) => d.length)).toEqual([2, 0]);
  expect(closed).toBe(false);
  expect((await take.next())?.text).toBe("Rename the helper");
  expect(await take.next()).toBeNull();
  expect(closed).toBe(true);
});
