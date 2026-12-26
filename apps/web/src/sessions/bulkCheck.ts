import type { Remote } from "@openvandra/keywire/state";
import { checkUpdate, refreshAgents, type Update } from "@vandra/app";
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
          answer = { update: await checkUpdate(checkClient(node.client)) };
        } catch (error) {
          answer = { error: updateError(error) };
        }
        answered(node.entry.key, answer);
      }),
  );
}

// Have connected machines look again for their agents' releases, together;
// refused hears why one would not, apart from what its Vandra check said.
export async function bulkRefreshAgents(
  nodes: readonly NodeClient[],
  refused: (key: string, error: string) => void,
): Promise<void> {
  await Promise.all(
    nodes
      .filter((node) => node.entry.state === "connected")
      .map(async (node) => {
        try {
          const out = await refreshAgents(checkClient(node.client));
          if (!out.accepted) refused(node.entry.key, out.message || out.code);
        } catch (error) {
          refused(node.entry.key, error instanceof Error ? error.message : String(error));
        }
      }),
  );
}

function checkClient(client: Remote): Pick<Remote, "command"> {
  const signal = AbortSignal.timeout(30_000);
  return { command: (name, payload) => client.command(name, payload, { signal }) };
}
