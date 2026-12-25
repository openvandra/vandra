import { installUpdate, type Update } from "@vandra/app";
import { useEffect, useRef, useState } from "react";
import type { NodeClient } from "../node/nodes.ts";
import { UpdateConfirm } from "./UpdateConfirm.tsx";
import { installationUnconfirmed, updateEach, updateOrder } from "./update.ts";

interface UnconfirmedInstall {
  message: string;
  before: Update | undefined;
}

// useUpdateInstall asks Nodes to install their releases, the one this
// client goes through last, and keeps why each failed; those that refused
// for agents at work wait in its dialog, to ask again with force. With
// retry they try again a release they refuse since it failed there.
export function useUpdateInstall(
  entryKey: string,
  updates: Readonly<Record<string, Update | undefined>>,
) {
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [rawUncertain, setUncertain] = useState<Record<string, UnconfirmedInstall>>({});
  const [running, setRunning] = useState<NodeClient[]>([]);
  const [retrying, setRetrying] = useState("");
  const [busy, setBusy] = useState(false);
  const updatesRef = useRef(updates);
  updatesRef.current = updates;

  useEffect(() => {
    if (Object.keys(rawUncertain).length === 0) return;
    const settled = Object.entries(rawUncertain).some(
      ([key, entry]) => !installationUnconfirmed(updates[key], entry.before),
    );
    if (!settled) return;
    setUncertain((all) => {
      let changed = false;
      const next: Record<string, UnconfirmedInstall> = {};
      for (const [key, entry] of Object.entries(all)) {
        if (installationUnconfirmed(updates[key], entry.before)) next[key] = entry;
        else changed = true;
      }
      return changed ? next : all;
    });
  }, [rawUncertain, updates]);

  const install = async (targets: NodeClient[], force = false, retry = "") => {
    setBusy(true);
    const snapshots = new Map(targets.map((n) => [n.entry.key, updatesRef.current[n.entry.key]]));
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
      for (const [n, why] of result.uncertain) {
        next[n.entry.key] = { message: why, before: snapshots.get(n.entry.key) };
      }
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
  const uncertain: Record<string, string> = {};
  for (const [key, entry] of Object.entries(rawUncertain)) {
    if (installationUnconfirmed(updates[key], entry.before)) {
      uncertain[key] = entry.message;
    }
  }
  return { install, forget, errors, uncertain, busy, dialog };
}
