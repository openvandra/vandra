import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { commandResult } from "./command.ts";
import { ConfigureAgentSchema } from "./gen/vandra/app/v1/agent_manage_pb.ts";
import type { Antigravity } from "./gen/vandra/app/v1/antigravity_pb.ts";
import {
  AntigravitySchema,
  DiscoverAgentModelsSchema,
} from "./gen/vandra/app/v1/antigravity_pb.ts";

export type { Antigravity };
export const ANTIGRAVITY = "antigravity";
// usesACP is the mode a Network's setting sets: ACP until a person chooses.
export const usesACP = (d: Antigravity | undefined) => !d || d.changedMs === 0n || d.acp;
// antigravityChosen is whether a person chose the mode.
export const antigravityChosen = (d: Antigravity | undefined) => !!d && d.changedMs > 0n;
export const decodeAntigravity = (data: Uint8Array) => fromBinary(AntigravitySchema, data);
export function saveAntigravity(client: Pick<Remote, "command">, acp: boolean) {
  return client.command(
    "agent.configure",
    toBinary(ConfigureAgentSchema, create(ConfigureAgentSchema, { antigravityAcp: acp })),
  );
}
export function discoverAgentModels(client: Pick<Remote, "command">, agent: string) {
  return commandResult(
    client,
    "agent.discoverModels",
    toBinary(DiscoverAgentModelsSchema, create(DiscoverAgentModelsSchema, { agent })),
  );
}
