import { installUpdate } from "@vandra/app";
import { useState } from "react";
import type { NodeClient } from "../node/nodes.ts";
import { UpdateConfirm } from "./UpdateConfirm.tsx";
import { updateEach, updateOrder } from "./update.ts";

// useUpdateInstall asks Nodes to install their releases, the one this
// client goes through last, and keeps why each failed; those that refused
// for agents at work wait in its dialog, to ask again with force. With
// retry they try again a release they refuse since it failed there.
export function useUpdateInstall(entryKey: string) {
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [uncertain, setUncertain] = useState<Record<string, string>>({});
  const [running, setRunning] = useState<NodeClient[]>([]);
  const [retrying, setRetrying] = useState("");
  const [busy, setBusy] = useState(false);
  const install = async (targets: NodeClient[], force = false, retry = "") => {
    setBusy(true);
    const result = await updateEach(
      updateOrder(targets, (n) => n.entry.key === entryKey),
      (n) =>
        installUpdate(
          {
            command: (name, payload) =>
              n.client.command(name, payload, { signal: AbortSignal.timeout(30_000) }),
          },
          force,
          retry,
        ),
      force,
    );
    setErrors((all) => {
      const next = { ...all };
      for (const n of targets) delete next[n.entry.key];
      for (const [n, why] of result.failed) next[n.entry.key] = why;
      return next;
    });
    setUncertain((all) => {
      const next = { ...all };
      for (const n of targets) delete next[n.entry.key];
      for (const [n, why] of result.uncertain) next[n.entry.key] = why;
      return next;
    });
    setRunning(result.running);
    setRetrying(retry);
    setBusy(false);
    return result;
  };
  const dialog = (
    <UpdateConfirm
      nodes={running}
      busy={busy}
      onCancel={() => setRunning([])}
      onConfirm={() => void install(running, true, retrying)}
    />
  );
  // forget drops why targets last failed, as they are asked again.
  const forget = (targets: NodeClient[]) => {
    setUncertain((all) => {
      const next = { ...all };
      for (const n of targets) delete next[n.entry.key];
      return next;
    });
    setErrors((all) => {
      const next = { ...all };
      for (const n of targets) delete next[n.entry.key];
      return next;
    });
  };
  return { install, forget, errors, uncertain, busy, dialog };
}
