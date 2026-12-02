import { checkUpdate, type Update } from "@vandra/app";
import type { NodeClient } from "../node/nodes.ts";
import { updateError } from "./update.ts";

export type CheckAnswer = { update: Update } | { error: string };

// Check connected machines together. Each answer settles independently so a
// failed connection cannot hide another machine's result.
export async function bulkCheck(
  nodes: readonly NodeClient[],
  answered: (key: string, answer: CheckAnswer) => void,
): Promise<void> {
  await Promise.all(
    nodes
      .filter((node) => node.entry.state === "connected")
      .map(async (node) => {
        let answer: CheckAnswer;
        try {
          answer = { update: await checkUpdate(node.client) };
        } catch (error) {
          answer = { error: updateError(error) };
        }
        answered(node.entry.key, answer);
      }),
  );
}
