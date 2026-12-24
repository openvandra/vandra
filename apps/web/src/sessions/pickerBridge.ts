import type { Model } from "@vandra/app";
import { effortFor } from "./modelChoice.ts";
import type { Said } from "./pickerDone.ts";

type BridgeSelection = { agent: string; model: string; offer: Model | undefined; effort: string };

export type OpenedBridge = { provider: string; take: () => Said | undefined };

// Opening the bridge and seeing the provider in the mirror can finish in
// either order. A newer choice supersedes this one until both have happened.
export function bridgePicks() {
  let current: BridgeSelection | undefined;
  return {
    clear() {
      current = undefined;
    },
    adjust(effort: string) {
      if (!current) return false;
      current.effort = effort;
      return true;
    },
    async open(request: Promise<string>, pick: BridgeSelection): Promise<OpenedBridge | undefined> {
      const mine = { ...pick };
      current = mine;
      let provider: string;
      try {
        provider = await request;
      } catch (error) {
        if (current !== mine) return;
        current = undefined;
        throw error;
      }
      if (current !== mine) return;
      return {
        provider,
        take() {
          if (current !== mine) return;
          current = undefined;
          return {
            agent: mine.agent,
            choice: { provider, model: mine.model, effort: effortFor(mine.offer, mine.effort) },
          };
        },
      };
    },
  };
}
