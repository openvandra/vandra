import { ComputerIcon, SmartPhone01Icon } from "@hugeicons/core-free-icons";
import type { AppCommands, NodeRow, Pairing } from "@vandra/app";
import { useEffect, useRef, useState } from "react";
import { CodeReadout } from "@/components/code-readout";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import styles from "../shared/Doodle.module.css";
import { brandPalette, DoodleBox } from "../shared/Doodle.tsx";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { nodeIcon } from "../shared/nodeIcon.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { notify } from "../shared/shell.ts";
import { Critter } from "./Critter.tsx";
import { NodeLabel } from "./NodeLabel.tsx";
import { pairingTitle } from "./pairings.ts";
import { routeHref } from "./route.ts";
import { useExpiry } from "./useExpiry.ts";

export function PairingApproval({
  pairings,
  commandsFor,
  multi,
  entryKey,
}: {
  pairings: NodeRow<Pairing>[];
  commandsFor: (node: string) => AppCommands;
  multi: boolean;
  entryKey: string;
}) {
  const pairing = pairings.find(({ row }) => row.expiresMs > BigInt(Date.now()));
  useExpiry(pairing?.row.expiresMs);
  const seen = useRef(new Set<string>());
  useEffect(() => {
    // Retain only live ids so notification history is bounded by the collection.
    const live = new Set(pairings.map((p) => p.id));
    seen.current = new Set([...seen.current].filter((id) => live.has(id)));
    const looking = document.visibilityState === "visible" && document.hasFocus();
    for (const p of pairings) {
      if (Number(p.row.expiresMs) <= Date.now() || seen.current.has(p.id)) continue;
      seen.current.add(p.id);
      if (!looking)
        notify(
          pairingTitle(p.row),
          t("pairing.notice"),
          routeHref(multi ? { kind: "nodes", node: p.node.key } : { kind: "devices" }, entryKey),
        );
    }
  }, [pairings, multi, entryKey]);
  return (
    pairing && (
      <Approval
        key={pairing.id}
        pairing={pairing.row}
        commands={commandsFor(pairing.node.key)}
        {...(multi ? { label: <NodeLabel node={pairing.node} /> } : {})}
      />
    )
  );
}

function Approval({
  pairing,
  commands,
  label,
}: {
  pairing: Pairing;
  commands: AppCommands;
  label?: React.ReactNode;
}) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const answer = async (allow: boolean) => {
    setBusy(true);
    setError("");
    try {
      const out = await commands.answerPairing(pairing.id, allow);
      if (!out.accepted) setError(t("command.rejected", { message: out.message }));
    } catch (e) {
      setError(t("devices.failed", { error: e instanceof Error ? e.message : String(e) }));
    } finally {
      setBusy(false);
    }
  };
  if (useMasking()) return null;
  const shown = <CodeReadout value={pairing.code} group={3} label={t("pairing.code")} />;
  const code = (
    <DoodleBox width={240} height={80} seed={9} draw boil className="mx-auto">
      {shown}
    </DoodleBox>
  );
  return (
    <Dialog open>
      <DialogContent showCloseButton={false} className={`${brandPalette} ${styles.scene}`}>
        <div className="flex justify-center pt-6">
          <div className={styles.hop}>
            <Critter
              id={pairing.id}
              mood="looking"
              size={72}
              icon={pairing.node ? ComputerIcon : nodeIcon(pairing.os, SmartPhone01Icon)}
            />
          </div>
        </div>
        <DialogHeader className="items-center text-center">
          <DialogTitle>
            {pairingTitle(pairing)}
            {label && <> {label}</>}
          </DialogTitle>
          <DialogDescription>{t("pairing.hint")}</DialogDescription>
        </DialogHeader>
        {code}
        {error && (
          <FieldError key={error} className={styles.nudge}>
            {error}
          </FieldError>
        )}
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={() => void answer(false)}>
            {t("pairing.deny")}
          </Button>
          <Button disabled={busy} onClick={() => void answer(true)}>
            {t("pairing.allow")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
