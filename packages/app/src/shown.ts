import type { CommandOutcome, Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { commandResult } from "./command.ts";
import {
  PrepareShownSchema,
  type ShownPrepare,
  ShownPrepareSchema,
  type ShownTurnFile,
  ShownTurnFilesSchema,
  ShowTurnFilesSchema,
} from "./gen/vandra/app/v1/shown_pb.ts";

export * from "./gen/vandra/app/v1/shown_pb.ts";

// PREPARES holds, by a shown file's blob name, where the Node's hashing
// of a file shown by reference stands.
export const PREPARES = "prepares";

export const decodeShownPrepare = (data: Uint8Array): ShownPrepare =>
  fromBinary(ShownPrepareSchema, data);

// prepareShown asks the Node to hash the file shown as blob, so that it
// can be read.
export const prepareShown = (
  client: Pick<Remote, "command">,
  blob: string,
): Promise<CommandOutcome> =>
  client.command(
    "file.prepare",
    toBinary(PrepareShownSchema, create(PrepareShownSchema, { blob })),
  );

// showTurnFiles attaches files on the Node's machine to session's active turn.
export async function showTurnFiles(
  client: Pick<Remote, "command">,
  session: string,
  paths: string[],
): Promise<ShownTurnFile[]> {
  const args = toBinary(ShowTurnFilesSchema, create(ShowTurnFilesSchema, { session, paths }));
  return fromBinary(ShownTurnFilesSchema, await commandResult(client, "file.show", args)).shown;
}
