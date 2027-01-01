import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { UpdateSessionSchema } from "./gen/vandra/app/v1/app_pb.ts";
import {
  type RouterInfo,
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

// Older Nodes published one Network instance without a scope flag.
const legacyNetworkIds: readonly string[] = ["sticky"];
export function isNetworkRouter(router: Pick<RouterInfo, "id" | "networkInstance">) {
  return router.networkInstance ?? legacyNetworkIds.includes(router.id);
}

type Bindings = Record<string, string>;

export function routerBindings(
  held: RouterSettings | undefined,
  node: string,
  peers: string[],
  id: string,
  networkIds: readonly string[] = legacyNetworkIds,
) {
  const rows: Bindings = { ...held?.nodes };
  if (!Object.keys(rows).length) {
    const soleRouter = networkIds.length === 1 ? networkIds[0] : undefined;
    const shared = held?.router && networkIds.includes(held.router) ? held.router : soleRouter;
    if (shared) for (const peer of peers) rows[peer] = shared;
  }
  rows[node] = networkIds.includes(id) ? id : `${id}@${node}`;
  return rows;
}

export function routerChoice(
  held: RouterSettings | undefined,
  node: string,
  peers: string[],
  id: string,
  networkIds: readonly string[] = legacyNetworkIds,
) {
  if (id === "manual" || (networkIds.includes(id) && !Object.keys(held?.nodes ?? {}).length))
    return id;
  return routerBindings(held, node, peers, id, networkIds);
}

export function previewRouter(
  held: RouterSettings | undefined,
  peers: string[],
  choice: string | Bindings,
) {
  const before: Bindings = held?.nodes ?? {};
  const network = typeof choice === "string";
  const nodes: Bindings = network ? {} : choice;
  const ids = new Set([...peers, ...Object.keys(before), ...Object.keys(nodes)]);
  const changes = Array.from(ids, (node) => ({
    node,
    from: before[node] ?? effectiveRouter(held, node),
    to: typeof choice === "string" ? choice : (nodes[node] ?? "Unbound"),
    removable: !network && !!nodes[node] && !peers.includes(node),
  }));
  return { choice, changes, network };
}

export function removeRouterBinding(rows: Bindings, node: string) {
  const next = { ...rows };
  delete next[node];
  return next;
}

export function encodeRouterSave(choice: string | Bindings, confirmed: boolean) {
  if (!confirmed) throw new Error("Review and confirm the routing change first.");
  if (typeof choice !== "string" && !Object.keys(choice).length)
    throw new Error("Choose Manual to clear the table.");
  const request =
    typeof choice === "string"
      ? { router: choice, confirm: true }
      : { nodes: choice, confirm: true };
  return toBinary(SaveRouterSchema, create(SaveRouterSchema, request));
}

export function saveRouter(
  client: Pick<Remote, "command">,
  choice: string | Bindings,
  confirmed: boolean,
) {
  return client.command("router.save", encodeRouterSave(choice, confirmed));
}
export function setRouter(client: Pick<Remote, "command">, sessionId: string, router: string) {
  return client.command(
    "session.update",
    toBinary(UpdateSessionSchema, create(UpdateSessionSchema, { sessionId, router })),
  );
}
