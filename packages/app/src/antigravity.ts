import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  AntigravitySchema,
  DiscoverAgentModelsSchema,
  SaveAntigravitySchema,
} from "./gen/vandra/app/v1/antigravity_pb.ts";

export type { Antigravity } from "./gen/vandra/app/v1/antigravity_pb.ts";
export const ANTIGRAVITY = "antigravity";
export const decodeAntigravity = (data: Uint8Array) => fromBinary(AntigravitySchema, data);
export function saveAntigravity(client: Pick<Remote, "command">, acp: boolean) {
  return client.command(
    "antigravity.save",
    toBinary(SaveAntigravitySchema, create(SaveAntigravitySchema, { acp })),
  );
}
export function discoverAgentModels(client: Pick<Remote, "query">, agent: string) {
  return client.query(
    "agent.discoverModels",
    toBinary(DiscoverAgentModelsSchema, create(DiscoverAgentModelsSchema, { agent })),
  );
}
