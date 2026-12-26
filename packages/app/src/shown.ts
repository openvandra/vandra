import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { API, command } from "./api.ts";
import {
  PrepareShownSchema,
  type ShownPrepare,
  ShownPrepareSchema,
  type ShownTurnFile,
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
  return (await command(client, API.fileShow, { session, paths })).shown;
}
