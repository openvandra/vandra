import type { Agent, Provider } from "@vandra/app";
import { useState, useSyncExternalStore } from "react";
import { agentPermissions } from "../shared/agentPermissions.ts";
import { applyDraftPick, type DraftChoices, draftChoices, offeredAgent } from "./draftChoices.ts";
import { type DraftPick, readDraftPick, rememberDraftPick } from "./draftPick.ts";
import type { Used } from "./lastChoices.ts";

// useDraftChoices holds what a draft on node picked, kept over reloads
// until a conversation starts there (at sinceMs); the rest follows
// configured per-agent default permissions, then used.
export function useDraftChoices(
  node: string,
  agents: Agent[],
  providers: Provider[],
  used: readonly Used[],
  sinceMs: number,
  noProject = false,
) {
  const defaultPermissions = useSyncExternalStore(
    agentPermissions.subscribe,
    () => agentPermissions.all,
  );
  const [state, setState] = useState<{ node: string; value: DraftPick }>(() => ({
    node,
    value: readDraftPick(node),
  }));
  if (state.node !== node) setState({ node, value: readDraftPick(node) });
  const pick = (value: Partial<DraftChoices>) => {
    setState({ node, value: rememberDraftPick(node, value) });
  };
  // A conversation started since the pick sets the choices instead.
  const picked = state.value.ms >= sinceMs ? state.value.pick : {};
  const activePick =
    state.node === node && agents.some((a) => a.id === offeredAgent(agents, picked.agent))
      ? picked
      : {};
  const choices = draftChoices(agents, providers, used, activePick, noProject, defaultPermissions);
  const choose = (field: keyof DraftChoices, value: string) => {
    pick(
      applyDraftPick(
        agents,
        providers,
        used,
        activePick,
        [[field, value]],
        defaultPermissions,
        noProject,
      ),
    );
  };
  // chooseAll changes several fields at once, in order, as one choice.
  const chooseAll = (changes: readonly (readonly [keyof DraftChoices, string])[]) => {
    pick(
      applyDraftPick(agents, providers, used, activePick, changes, defaultPermissions, noProject),
    );
  };
  return { choices, choose, chooseAll };
}
