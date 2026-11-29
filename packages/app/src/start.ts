import type { CommandOutcome, Remote } from "@bowl42/keywire/state";
import { create, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import { type StartSettings, StartSettingsSchema } from "./gen/vandra/app/v1/app_pb.ts";

// START_SETTINGS holds, under START_SETTINGS_ID, how a Node starts the
// sessions agents ask for.
export const START_SETTINGS = "start_settings";
export const START_SETTINGS_ID = "start";

export const decodeStartSettings = (data: Uint8Array): StartSettings =>
  fromBinary(StartSettingsSchema, data);

// setStartSettings replaces how the Node starts what agents ask for.
export function setStartSettings(
  client: Remote,
  settings: MessageInitShape<typeof StartSettingsSchema>,
): Promise<CommandOutcome> {
  return client.command(
    "start.settings",
    toBinary(StartSettingsSchema, create(StartSettingsSchema, settings)),
  );
}
