import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { API, declared } from "./api.ts";
import { commandResult } from "./command.ts";
import {
  type MessageResult,
  MessageResultSchema,
  SendSessionMessageSchema,
  WaitedMessagesSchema,
  WaitMessagesSchema,
} from "./gen/vandra/app/v1/app_pb.ts";

// sendSessionMessage posts a message from the calling device to a session URI.
export async function sendSessionMessage(
  client: Pick<Remote, "command">,
  to: string,
  text: string,
  reply = false,
): Promise<MessageResult> {
  const args = toBinary(
    SendSessionMessageSchema,
    create(SendSessionMessageSchema, { to, text, reply }),
  );
  return fromBinary(
    MessageResultSchema,
    await commandResult(client, declared(API.messageSend).name, args),
  );
}

// waitMessages checks the calling device's open asks (or named message
// URIs/IDs), takes settled replies, and returns where each stands.
export async function waitMessages(
  client: Pick<Remote, "command">,
  messages: string[] = [],
): Promise<MessageResult[]> {
  const args = toBinary(WaitMessagesSchema, create(WaitMessagesSchema, { messages }));
  return fromBinary(
    WaitedMessagesSchema,
    await commandResult(client, declared(API.messageWait).name, args),
  ).results;
}
