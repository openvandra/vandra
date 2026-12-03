import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import {
  TerminalInputSchema,
  TerminalOpenSchema,
  TerminalScreenSchema,
} from "./gen/vandra/app/v1/terminal_pb.ts";

export async function openWorkspaceTerminal(
  client: Remote,
  session: string,
  terminal: string,
  start: boolean,
) {
  const args = toBinary(
    TerminalOpenSchema,
    create(TerminalOpenSchema, { session, terminal, start }),
  );
  const ch = await client.openChannel("terminal.view", args);
  return {
    async next() {
      const b = await ch.recv();
      if (b === null) throw new Error("Terminal connection ended");
      return fromBinary(TerminalScreenSchema, b);
    },
    send(action: NonNullable<MessageInitShape<typeof TerminalInputSchema>["action"]>) {
      return ch.send(toBinary(TerminalInputSchema, create(TerminalInputSchema, { action })));
    },
    end: () => ch.abandon(),
  };
}
