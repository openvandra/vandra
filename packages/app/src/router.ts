import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { UpdateSessionSchema } from "./gen/vandra/app/v1/app_pb.ts";
import {
  RouterInfoSchema,
  RouterSettingsSchema,
  SaveRouterSchema,
} from "./gen/vandra/app/v1/router_pb.ts";

export type { RouterInfo, RouterSettings } from "./gen/vandra/app/v1/router_pb.ts";
export const ROUTERS = "routers";
export const ROUTER_SETTINGS = "router-settings";
export const decodeRouter = (data: Uint8Array) => fromBinary(RouterInfoSchema, data);
export const decodeRouterSettings = (data: Uint8Array) => fromBinary(RouterSettingsSchema, data);
export function saveRouter(client: Pick<Remote, "command">, router: string) {
  return client.command(
    "router.save",
    toBinary(SaveRouterSchema, create(SaveRouterSchema, { router })),
  );
}
export function setRouter(client: Pick<Remote, "command">, sessionId: string, router: string) {
  return client.command(
    "session.update",
    toBinary(UpdateSessionSchema, create(UpdateSessionSchema, { sessionId, router })),
  );
}
