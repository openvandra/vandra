import { create, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { API, declared } from "./api.ts";
import {
  TerminalInputSchema,
  TerminalOpenSchema,
  TerminalScreenSchema,
} from "./gen/vandra/app/v1/terminal_pb.ts";

export function openWorkspaceTerminal(
  client: Remote,
  session: string,
  terminal: string,
  start: boolean,
) {
  return openTerminal(client, { session, terminal, start });
}

export async function openTerminal(
  client: Remote,
  target: MessageInitShape<typeof TerminalOpenSchema>,
) {
  const args = toBinary(TerminalOpenSchema, create(TerminalOpenSchema, target));
  const ch = await client.openChannel(declared(API.terminalView).name, args);
  return {
    async next() {
      const b = await ch.recv();
      if (b === null) throw new Error("Terminal connection ended");
      return fromBinary(TerminalScreenSchema, b);
    },
    send(action: NonNullable<MessageInitShape<typeof TerminalInputSchema>["action"]>) {
      return ch.send(toBinary(TerminalInputSchema, create(TerminalInputSchema, { action })));
    },
    upload(file: Blob) {
      return client.writeBlob("upload/", file);
    },
    end: () => ch.abandon(),
  };
}
