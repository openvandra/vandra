import type { Invite } from "@vandra/app";
import { useState } from "react";
import { CodeReadout } from "@/components/code-readout";
import { QrCode } from "@/components/qr-code";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import styles from "../shared/Doodle.module.css";
import { brandPalette, DoodleBox, InkDots } from "../shared/Doodle.tsx";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateCopy as CopyButton } from "../shared/PrivateCopy.tsx";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { linkHost, scannable } from "./devices.ts";
import { clock } from "./turns.ts";
import { useExpiry } from "./useExpiry.ts";

export function PairCode({
  invite,
  error,
  onNewCode,
}: {
  invite: Invite | undefined;
  error: string;
  onNewCode: () => void;
}) {
  const [chosen, setChosen] = useState<string>();
  useExpiry(invite?.expiresMs);
  if (useMasking()) return <>***</>;
  const expired = invite && Number(invite.expiresMs) <= Date.now();
  const links = invite?.links ?? [];
  const shown = chosen && links.includes(chosen) ? chosen : (scannable(links) ?? links[0]);
  return (
    <div className={`${brandPalette} ${styles.scene} flex flex-col items-center gap-6 py-6`}>
      {error || expired ? (
        <>
          <DoodleBox width={288} height={288} radius={28} seed={6} draw>
            {error ? (
              <FieldError className={`${styles.nudge} px-6 text-center`}>{error}</FieldError>
            ) : (
              <p className="px-6 text-center text-muted-foreground text-sm">
                {t("devices.expiredCode")}
              </p>
            )}
          </DoodleBox>
          <Button variant="outline" size="sm" onClick={onNewCode}>
            {t("devices.newCode")}
          </Button>
        </>
      ) : !invite ? (
        <DoodleBox width={288} height={288} radius={28} seed={6} draw>
          <InkDots />
        </DoodleBox>
      ) : shown ? (
        <>
          <DoodleBox width={288} height={288} radius={28} seed={6} draw>
            <div className={styles.fade}>
              <QrCode value={shown} size={224} label={t("devices.qr")} />
            </div>
          </DoodleBox>
          <Select
            items={links.map((link) => ({ value: link, label: linkHost(link) }))}
            value={shown}
            onValueChange={(link) => link && setChosen(link)}
          >
            <SelectTrigger size="sm" className="w-56" aria-label={t("devices.address")}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {links.map((link) => (
                <SelectItem key={link} value={link}>
                  {linkHost(link)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <a aria-label={t("devices.inviteLink")} href={shown} className="sr-only">
            {shown}
          </a>
          {invite.reach && <CodeReadout value={invite.reach} label={t("devices.reach")} />}
          <span className="text-muted-foreground text-xs tabular-nums">
            {t("devices.expires", { when: clock(Number(invite.expiresMs)) })}
          </span>
          <CopyButton
            value={shown}
            variant="outline"
            size="sm"
            showLabel
            labels={{
              copy: t("devices.copyLink"),
              copied: t("devices.copied"),
              failed: t("devices.copyFailed"),
            }}
          />
        </>
      ) : (
        <DoodleBox width={288} height={288} radius={28} seed={6} draw>
          <FieldError className={`${styles.nudge} px-6 text-center`}>
            {t("devices.unreachable")}
          </FieldError>
        </DoodleBox>
      )}
    </div>
  );
}
