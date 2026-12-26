import { create, toBinary } from "@bufbuild/protobuf";
import { Failure } from "@openvandra/keywire/state";
import { expect, test } from "vitest";
import { earlierCount, openingPlace } from "./compat.ts";
import { TranscriptPlaceSchema } from "./gen/vandra/app/v1/app_pb.ts";

const answering = (answer: () => Promise<never> | Promise<unknown>) => ({
  readLog: () => answer() as never,
  query: () => answer() as never,
});
const refused = (code: string) => () => Promise.reject(new Failure(code, code));

test("a Node without transcript.from opens from a count of items", async () => {
  expect(await openingPlace(answering(refused("not_found")), "s", 1)).toBe(undefined);
  expect(await openingPlace(answering(refused("timeout")), "s", 1)).toBe(undefined);
  const place = toBinary(
    TranscriptPlaceSchema,
    create(TranscriptPlaceSchema, { epoch: new Uint8Array(16), offset: 7n }),
  );
  expect(
    (
      await openingPlace(
        answering(() => Promise.resolve(place)),
        "s",
        1,
      )
    )?.offset,
  ).toBe(7n);
});

test("earlier entries are read by the bytes the Node says, by a count where it says nothing", async () => {
  const at = (offset: bigint) => () =>
    Promise.resolve(
      toBinary(
        TranscriptPlaceSchema,
        create(TranscriptPlaceSchema, { epoch: new Uint8Array(16), offset }),
      ),
    );
  const epoch = new Uint8Array(16);
  expect(await earlierCount(answering(at(70n)), "s", epoch, 100n, 1)).toBe(30);
  expect(await earlierCount(answering(refused("not_found")), "s", epoch, 100n, 1)).toBe(undefined);
  // An answer that is no place before is no answer.
  expect(await earlierCount(answering(at(100n)), "s", epoch, 100n, 1)).toBe(undefined);
});
