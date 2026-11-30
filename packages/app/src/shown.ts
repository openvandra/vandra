import type { CommandOutcome, Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  PrepareShownSchema,
  type ShownPrepare,
  ShownPrepareSchema,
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
    "shown.prepare",
    toBinary(PrepareShownSchema, create(PrepareShownSchema, { blob })),
  );
