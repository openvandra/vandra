import { Failure, type Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  TranscriptBackSchema,
  TranscriptFromSchema,
  TranscriptPlaceSchema,
} from "./gen/vandra/app/v1/app_pb.ts";
import { liveLog } from "./live.ts";

// The web is served from one place to Nodes of every version: what a Node
// does not serve yet, it answers "not_found", and the web does without.

// unserved says e is a Node's answer that it serves no such query or log.
export const unserved = (e: unknown) => e instanceof Failure && e.code === "not_found";

// rowsInstead says e is a Node's answer that it does not follow a
// session's live log: it serves none, or follows too much live already.
// Its items are then followed whole from live/<session>.
export const rowsInstead = (e: unknown) =>
  unserved(e) || (e instanceof Failure && e.code === "full");

// unanswered are the codes of a Failure that is not the Node's answer.
const unanswered = new Set(["unreachable", "timeout"]);

// servesLiveLog says whether the Node keeps session's live log: true or
// false once it has answered, undefined if it could not be asked.
export async function servesLiveLog(
  client: Pick<Remote, "readLog">,
  session: string,
): Promise<boolean | undefined> {
  try {
    await client.readLog(liveLog(session), new Uint8Array(16), 0n, 1);
    return true;
  } catch (e) {
    if (rowsInstead(e)) return false;
    // Any other answer is from a Node that serves the log; with none, as
    // while not connected, it is asked again later.
    return e instanceof Failure && !unanswered.has(e.code) ? true : undefined;
  }
}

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
  return fromBinary(TranscriptPlaceSchema, await client.query("transcript.from", args));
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
    offset = fromBinary(TranscriptPlaceSchema, await client.query("transcript.back", args)).offset;
  } catch {
    return undefined;
  }
  return offset < before ? Number(before - offset) : undefined;
}
