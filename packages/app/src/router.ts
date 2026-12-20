import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { UpdateSessionSchema } from "./gen/vandra/app/v1/app_pb.ts";
import {
  RouterInfoSchema,
  type RouterSettings,
  RouterSettingsSchema,
  SaveRouterSchema,
} from "./gen/vandra/app/v1/router_pb.ts";

export type { RouterInfo, RouterSettings } from "./gen/vandra/app/v1/router_pb.ts";
export const ROUTERS = "routers";
export const ROUTER_SETTINGS = "router-settings";
export const decodeRouter = (data: Uint8Array) => fromBinary(RouterInfoSchema, data);
export const decodeRouterSettings = (data: Uint8Array) => fromBinary(RouterSettingsSchema, data);
export function effectiveRouter(held: RouterSettings | undefined, node: string) {
  if (!held || !Object.keys(held.nodes).length) return held?.router || "manual";
  return held.nodes[node]?.split("@")[0] || "Unbound";
}

export function routerBindings(
  held: RouterSettings | undefined,
  node: string,
  peers: string[],
  id: string,
) {
  const rows: Record<string, string> = { ...held?.nodes };
  for (const peer of peers) rows[peer] ??= "sticky";
  rows[node] = `${id}@${node}`;
  return rows;
}

export function encodeRouterSave(choice: string | Record<string, string>) {
  const request =
    typeof choice === "string" ? { router: choice } : { nodes: choice, confirm: true };
  return toBinary(SaveRouterSchema, create(SaveRouterSchema, request));
}

export function saveRouter(
  client: Pick<Remote, "command">,
  choice: string | Record<string, string>,
) {
  return client.command("router.save", encodeRouterSave(choice));
}
export function setRouter(client: Pick<Remote, "command">, sessionId: string, router: string) {
  return client.command(
    "session.update",
    toBinary(UpdateSessionSchema, create(UpdateSessionSchema, { sessionId, router })),
  );
}
