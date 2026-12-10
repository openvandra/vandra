import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { commandResult } from "./command.ts";
import {
  type MessageResult,
  MessageResultSchema,
  SendSessionMessageSchema,
  WaitedMessagesSchema,
  WaitMessagesSchema,
} from "./gen/vandra/app/v1/app_pb.ts";

// sendSessionMessage posts a message from session to another session URI.
export async function sendSessionMessage(
  client: Pick<Remote, "command">,
  session: string,
  to: string,
  text: string,
  reply = false,
): Promise<MessageResult> {
  const args = toBinary(
    SendSessionMessageSchema,
    create(SendSessionMessageSchema, { session, to, text, reply }),
  );
  return fromBinary(MessageResultSchema, await commandResult(client, "message.send", args));
}

// waitMessages checks session's open asks (or named message URIs/IDs), takes
// settled replies, and returns where each stands.
export async function waitMessages(
  client: Pick<Remote, "command">,
  session: string,
  messages: string[] = [],
): Promise<MessageResult[]> {
  const args = toBinary(WaitMessagesSchema, create(WaitMessagesSchema, { session, messages }));
  return fromBinary(WaitedMessagesSchema, await commandResult(client, "message.wait", args))
    .results;
}
