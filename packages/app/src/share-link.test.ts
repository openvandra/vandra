import { create, fromBinary } from "@bufbuild/protobuf";
import { expect, test } from "vitest";
import {
  AddSharedSchema,
  addShared,
  decodeShareLink,
  encodeShareLink,
  ShareLinkSchema,
} from "./index.ts";

test("share fragments round trip without padding and reject malformed or oversized seeds", () => {
  const link = create(ShareLinkSchema, {
    invite: new Uint8Array([1]),
    inviteSeed: new Uint8Array(32),
    reach: { network: new Uint8Array(32), nodeKey: new Uint8Array(32) },
  });
  const encoded = encodeShareLink(link);
  expect(decodeShareLink(`#/share/${encoded}`)).toEqual(link);
  for (const input of [
    "",
    `${encoded}=`,
    "a".repeat(40000),
    encodeShareLink(create(ShareLinkSchema, { ...link, inviteSeed: new Uint8Array(31) })),
  ])
    expect(() => decodeShareLink(input)).toThrow();
});

test("saving an accepted share waits for its own Node and forwards rejection", async () => {
  const link = create(ShareLinkSchema, {
    reach: { network: new Uint8Array(32), nodeKey: new Uint8Array(32) },
  });
  const token = new Uint8Array([1, 2]);
  let payload: Uint8Array | undefined;
  await addShared(
    {
      command: async (name, data) => {
        expect(name).toBe("shared.add");
        payload = data;
        return { accepted: true, result: new Uint8Array() };
      },
    },
    token,
    link.reach!,
  );
  expect(fromBinary(AddSharedSchema, payload!).share).toEqual(token);
  await expect(
    addShared(
      {
        command: async () => ({ accepted: false, code: "denied", message: "refused" }),
      },
      token,
      link.reach!,
    ),
  ).rejects.toThrow("refused");
});
