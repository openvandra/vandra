import type { Remote } from "@openvandra/keywire/state";
import {
  AGENT_CATALOG,
  AGENT_CONFIGS,
  AGENT_INSTALLATIONS,
  AGENT_OPERATIONS,
  AGENTS,
  decodeAgent,
  decodeAgentConfig,
  decodeAgentInstallations,
  decodeAgentOperation,
  decodeAgentRecipe,
} from "@vandra/app";
import { useMemo } from "react";
import { useCollection } from "../node/hooks.ts";
import { type MachineAgentsInput, machineAgents } from "./machineAgents.ts";

// useMachineAgents mirrors a Node's agents as it manages them; undefined
// until the Node has told them, or where it manages none.
export function useMachineAgents(client: Remote) {
  const catalog = useCollection(client, AGENT_CATALOG);
  const configs = useCollection(client, AGENT_CONFIGS);
  const installations = useCollection(client, AGENT_INSTALLATIONS);
  const operations = useCollection(client, AGENT_OPERATIONS);
  const agents = useCollection(client, AGENTS);
  return useMemo(() => {
    if (!catalog || !configs || !installations || !operations || !agents) return undefined;
    const input: MachineAgentsInput = {
      catalog: catalog.map((r) => decodeAgentRecipe(r.data)),
      configs: configs.map((r) => decodeAgentConfig(r.data)),
      installations: new Map(installations.map((r) => [r.id, decodeAgentInstallations(r.data)])),
      operations: operations.map((r) => decodeAgentOperation(r.data)),
      agents: agents.map((r) => decodeAgent(r.data)),
    };
    return { ...input, lines: machineAgents(input) };
  }, [catalog, configs, installations, operations, agents]);
}
