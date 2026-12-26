import { create, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { type StartSettings, StartSettingsSchema } from "./gen/vandra/app/v1/app_pb.ts";

// START_SETTINGS holds, under START_SETTINGS_ID, how a Node starts the
// sessions agents ask for.
export const START_SETTINGS = "start-settings";
export const START_SETTINGS_ID = "start";

export const decodeStartSettings = (data: Uint8Array): StartSettings =>
  fromBinary(StartSettingsSchema, data);

// setStartSettings replaces how the Node starts what agents ask for.
export function setStartSettings(
  client: Remote,
  settings: MessageInitShape<typeof StartSettingsSchema>,
): Promise<CommandOutcome> {
  return client.command(
    "node.setStart",
    toBinary(StartSettingsSchema, create(StartSettingsSchema, settings)),
  );
}
