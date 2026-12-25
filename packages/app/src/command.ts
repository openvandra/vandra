import { Failure, type Remote } from "@openvandra/keywire/state";

// commandResult submits a state-changing command and returns the result
// bytes recorded by the Node, throwing Failure if the Node rejected it.
export async function commandResult(
  client: Pick<Remote, "command">,
  name: string,
  payload?: Uint8Array,
): Promise<Uint8Array> {
  const outcome = await client.command(name, payload);
  if (!outcome.accepted) throw new Failure(outcome.code, outcome.message);
  return outcome.result ?? new Uint8Array();
}
