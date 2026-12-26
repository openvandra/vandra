import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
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

type Bindings = Record<string, string>;

export function routerBindings(
  held: RouterSettings | undefined,
  node: string,
  peers: string[],
  id: string,
) {
  const rows: Bindings = { ...held?.nodes };
  if (!Object.keys(rows).length) {
    for (const peer of peers) rows[peer] = "sticky";
  }
  rows[node] = id === "sticky" ? id : `${id}@${node}`;
  return rows;
}

export function routerChoice(
  held: RouterSettings | undefined,
  node: string,
  peers: string[],
  id: string,
) {
  if (id === "manual" || (id === "sticky" && !Object.keys(held?.nodes ?? {}).length)) return id;
  return routerBindings(held, node, peers, id);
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
