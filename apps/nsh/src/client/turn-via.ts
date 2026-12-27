import type { TurnVia } from "@vandra/app";
import { viaName } from "../shared/turnVia.ts";
import type { Snapshot } from "./client.ts";

type Catalog = Pick<Snapshot, "nodeResourceId" | "nodeName" | "machines" | "agents" | "providers">;

export function nameTurnVia(via: TurnVia, agent: string, catalog: Catalog) {
  return viaName(via, { node: catalog.nodeResourceId, agent }, [
    ...catalog.machines.filter((machine) => machine.node !== catalog.nodeResourceId),
    {
      node: catalog.nodeResourceId,
      name: catalog.nodeName,
      agents: catalog.agents,
      providers: catalog.providers,
    },
  ]);
}
