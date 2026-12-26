import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { API, declared } from "./api.ts";
import {
  type CommandOutput,
  CommandOutputOpenSchema,
  CommandOutputSchema,
} from "./gen/vandra/app/v1/app_pb.ts";

// CommandFollow is a background command being followed.
export interface CommandFollow {
  // next resolves with what the Node says of it next, or null once the
  // Node has said all: the command has ended and all it printed is sent.
  next(): Promise<CommandOutput | null>;
  end(): void;
}

// followCommand follows background command task of session: what it
// prints, and how it stands, while it is followed.
export async function followCommand(
  client: Pick<Remote, "openChannel">,
  session: string,
  task: string,
): Promise<CommandFollow> {
  const ch = await client.openChannel(
    declared(API.commandOutput).name,
    toBinary(CommandOutputOpenSchema, create(CommandOutputOpenSchema, { session, task })),
  );
  return {
    async next() {
      const data = await ch.recv();
      return data === null ? null : fromBinary(CommandOutputSchema, data);
    },
    end: () => ch.abandon(),
  };
}
