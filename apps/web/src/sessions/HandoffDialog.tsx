import type { Remote } from "@bowl42/keywire/state";
import { ComputerIcon, SmartPhone01Icon } from "@hugeicons/core-free-icons";
import { DEVICES, decodeDevice, type NodeIdentity, openHandoff } from "@vandra/app";
import { useEffect, useMemo, useState } from "react";
import { QrCode } from "@/components/qr-code";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useCollection } from "../node/hooks.ts";
import styles from "../shared/Doodle.module.css";
import { brandPalette, DoodleBox, InkDots, Tie } from "../shared/Doodle.tsx";
import { t } from "../shared/messages.ts";
import { nodeIcon } from "../shared/nodeIcon.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { useLetIn } from "../shared/useLetIn.ts";
import { Critter } from "./Critter.tsx";
import { sameOrigin } from "./devices.ts";
import { usePhoneInvite } from "./PhoneInvite.tsx";
import { countdown, handedOffBy } from "./temporary.ts";

// HandoffDialog shows a code a phone scans to continue the session there:
// this machine under its umbrella, the code, and a phone asleep. When the
// phone comes in, it opens its umbrella, the line is drawn through, and
// the dialog closes itself.
export function HandoffDialog({
  open,
  onOpenChange,
  client,
  session,
  machine,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  client: Remote;
  session: string;
  machine: NodeIdentity;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl" closeLabel={t("markdown.close")}>
        <DialogHeader>
          <DialogTitle>{t("handoff.action")}</DialogTitle>
        </DialogHeader>
        {open && (
          <Scene
            client={client}
            session={session}
            machine={machine}
            onDone={() => onOpenChange(false)}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function Scene({
  client,
  session,
  machine,
  onDone,
}: {
  client: Remote;
  session: string;
  machine: NodeIdentity;
  onDone: () => void;
}) {
  const phone = usePhoneInvite(client, true, (c) => openHandoff(c, session));
  const rows = useCollection(client, DEVICES);
  const arrived = useMemo(
    () =>
      handedOffBy(
        (rows ?? []).map((r) => decodeDevice(r.data)),
        phone.id,
      ),
    [rows, phone.id],
  );
  const holding = useLetIn(!!arrived);
  useEffect(() => {
    if (arrived && !holding) onDone();
  }, [arrived, holding, onDone]);
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (arrived) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [arrived]);
  const link = phone.links && (sameOrigin(phone.links, location.origin) ?? phone.links[0]);
  return (
    <div
      className={`${brandPalette} ${styles.scene} flex items-end justify-center gap-6 pt-2 pb-1`}
    >
      <div className="flex w-32 flex-col items-center gap-2">
        <Critter
          id={machine.key}
          mood="happy"
          size={72}
          umbrella
          icon={nodeIcon(machine.os, ComputerIcon)}
        />
        <span className="line-clamp-2 min-h-10 max-w-full text-balance break-words text-center font-semibold text-sm">
          {machine.name}
        </span>
      </div>
      <div className="mb-6 flex flex-col items-center gap-2">
        <DoodleBox width={240} height={240} radius={26} seed={6} draw boil={!!link && !arrived}>
          {link ? (
            <div className={`${styles.fade} ${arrived ? "opacity-30" : ""}`}>
              <QrCode value={link} size={192} label={t("handoff.qr")} />
            </div>
          ) : phone.problem || phone.links ? (
            <FieldError className={`${styles.nudge} px-6 text-center`}>
              {phone.problem || t("devices.unreachable")}
            </FieldError>
          ) : (
            <InkDots />
          )}
        </DoodleBox>
        {link && (
          <a aria-label={t("handoff.link")} href={link} className="sr-only">
            {link}
          </a>
        )}
        <Tie width={240} tied={!!arrived} live={!!link} />
        <span className="text-muted-foreground text-xs tabular-nums" role="status">
          {arrived
            ? t("handoff.opened")
            : phone.expiresMs !== undefined
              ? countdown(phone.expiresMs, now)
              : " "}
        </span>
      </div>
      <div className="flex w-32 flex-col items-center gap-2">
        {arrived ? (
          <div className={styles.hop}>
            <div className={styles.joy}>
              <Critter
                id={arrived.key}
                mood="happy"
                size={72}
                umbrella
                icon={nodeIcon(arrived.os, SmartPhone01Icon)}
              />
            </div>
          </div>
        ) : (
          <Critter id="phone" mood="asleep" size={72} icon={SmartPhone01Icon} />
        )}
        <span
          className={`line-clamp-2 min-h-10 max-w-full text-balance break-words text-center font-semibold text-sm ${arrived ? "" : "text-muted-foreground"}`}
        >
          {arrived?.name || t("handoff.phone")}
        </span>
      </div>
    </div>
  );
}
