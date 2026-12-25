import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Failure, type Remote } from "@openvandra/keywire/state";
import { API, declared } from "./api.ts";
import {
  TranscriptBackSchema,
  TranscriptFromSchema,
  TranscriptPlaceSchema,
} from "./gen/vandra/app/v1/app_pb.ts";

// The web is served from one place to Nodes of every version: what a Node
// does not serve yet, it answers "not_found", and the web does without.

// unserved says e is a Node's answer that it serves no such query or log.
export const unserved = (e: unknown) => e instanceof Failure && e.code === "not_found";

// transcriptFrom says where to follow session's transcript from to be sent
// about bytes of its latest items, at least the last one.
export async function transcriptFrom(
  client: Pick<Remote, "query">,
  session: string,
  bytes: number,
): Promise<{ epoch: Uint8Array; offset: bigint }> {
  const args = toBinary(
    TranscriptFromSchema,
    create(TranscriptFromSchema, { session, bytes: BigInt(bytes) }),
  );
  return fromBinary(
    TranscriptPlaceSchema,
    await client.query(declared(API.transcriptFrom).name, args),
  );
}

// openingPlace is transcriptFrom's answer, or undefined where there is
// none, as from a Node that has no such query: the transcript is then
// followed from a count of its latest items.
export async function openingPlace(
  client: Pick<Remote, "query">,
  session: string,
  bytes: number,
): Promise<{ epoch: Uint8Array; offset: bigint } | undefined> {
  try {
    return await transcriptFrom(client, session, bytes);
  } catch {
    return undefined;
  }
}

// earlierCount is how many of session's transcript entries before before,
// under epoch, make about bytes, at least one; undefined where the Node
// does not say, as one without "transcript.back".
export async function earlierCount(
  client: Pick<Remote, "query">,
  session: string,
  epoch: Uint8Array,
  before: bigint,
  bytes: number,
): Promise<number | undefined> {
  const args = toBinary(
    TranscriptBackSchema,
    create(TranscriptBackSchema, { session, epoch, before, bytes: BigInt(bytes) }),
  );
  let offset: bigint;
  try {
    offset = fromBinary(
      TranscriptPlaceSchema,
      await client.query(declared(API.transcriptBack).name, args),
    ).offset;
  } catch {
    return undefined;
  }
  return offset < before ? Number(before - offset) : undefined;
}
