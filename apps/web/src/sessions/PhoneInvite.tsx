import { SmartPhone01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { type Device, decodeLan, LAN, openInvite, setLan } from "@vandra/app";
import { useEffect, useMemo, useRef, useState } from "react";
import { AgentAppRailLabel, railItem } from "@/components/agent-app/agent-app-rail";
import { QrCode } from "@/components/qr-code";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import {
  Popover,
  PopoverContent,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { SidebarMenuButton } from "@/components/ui/sidebar";
import { useCollection } from "../node/hooks.ts";
import styles from "../shared/Doodle.module.css";
import { brandPalette, DoodleBox, InkDots } from "../shared/Doodle.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { DeviceArrivals } from "./DeviceArrivals.tsx";
import { linkHost, phoneLinks } from "./devices.ts";
import { clock } from "./turns.ts";
import { useDeviceArrivals } from "./useDeviceArrivals.ts";
import { useExpiry } from "./useExpiry.ts";

// PhoneInvite, at the foot of the rail, shows an invite's QR code to scan
// with a phone while hovered, and on a click the addresses to choose which
// one it opens.
export function PhoneInvite({ client }: { client: Remote }) {
  const [peek, setPeek] = useState(false);
  const [open, setOpen] = useState(false);
  const [chosen, setChosen] = useState<string>();
  const phone = usePhoneInvite(client, peek || open);
  const arrivals = useDeviceArrivals(client, peek || open, true);
  const code = { phone, arrivals, chosen, onChoose: setChosen };
  return (
    <>
      <Popover open={peek && !open} onOpenChange={(next) => setPeek(next)}>
        <PopoverTrigger
          openOnHover
          delay={200}
          // A press opens the dialog, not the popover.
          onClick={(event) => {
            event.preventBaseUIHandler();
            setPeek(false);
            setOpen(true);
          }}
          render={
            <SidebarMenuButton
              data-slot="phone-invite"
              aria-label={t("devices.connectPhone")}
              className={railItem}
            />
          }
        >
          <HugeiconsIcon icon={SmartPhone01Icon} strokeWidth={2} />
          <AgentAppRailLabel>{t("devices.connectPhone")}</AgentAppRailLabel>
        </PopoverTrigger>
        <PopoverContent side="inline-end" align="end" sheet={false} className="w-auto">
          <PopoverHeader>
            <PopoverTitle>{t("devices.connectPhone")}</PopoverTitle>
          </PopoverHeader>
          <PhoneCode {...code} />
        </PopoverContent>
      </Popover>
      <PhoneInviteDialog open={open} onOpenChange={setOpen} code={code} />
    </>
  );
}

// PhoneInviteDialog shows an invite's QR code and the addresses to choose
// which one it opens; with client, it keeps the invite open itself.
export function PhoneInviteDialog({
  open,
  onOpenChange,
  ...from
}: { open: boolean; onOpenChange: (open: boolean) => void } & (
  | { code: Parameters<typeof PhoneCode>[0] }
  | { client: Remote }
)) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent closeLabel={t("markdown.close")}>
        <DialogHeader>
          <DialogTitle>{t("devices.connectPhone")}</DialogTitle>
        </DialogHeader>
        {"code" in from ? (
          <PhoneCode {...from.code} choose />
        ) : (
          <OwnPhoneCode client={from.client} open={open} />
        )}
      </DialogContent>
    </Dialog>
  );
}

function OwnPhoneCode({ client, open }: { client: Remote; open: boolean }) {
  const [chosen, setChosen] = useState<string>();
  const phone = usePhoneInvite(client, open);
  const arrivals = useDeviceArrivals(client, open, true);
  return (
    <PhoneCode phone={phone} arrivals={arrivals} chosen={chosen} onChoose={setChosen} choose />
  );
}

export type PhoneInviteState = {
  // links are what a phone could open, the one it scans best first;
  // undefined until an invite is open.
  links: string[] | undefined;
  expiresMs: bigint | undefined;
  // id names a handoff once a device used it.
  id: string | undefined;
  problem: string;
};

// Opened is an invite or a handoff: links to pair by, until expiresMs.
export type Opened = { links: string[]; expiresMs: bigint; id?: string };

// usePhoneInvite serves the local network, which a phone can reach, unless
// the Node serves it already or was started with it fixed. While wanted it
// keeps an invite open: another once it expires or the network served
// changes. open opens it: a pairing invite unless told otherwise.
export function usePhoneInvite(
  client: Remote,
  wanted: boolean,
  open: (client: Remote) => Promise<Opened> = openInvite,
): PhoneInviteState {
  const opener = useRef(open);
  opener.current = open;
  const rows = useCollection(client, LAN);
  const lan = useMemo(() => {
    const row = rows?.find((r) => r.id === LAN);
    return row && decodeLan(row.data);
  }, [rows]);
  const [error, setError] = useState("");
  const [held, setHeld] = useState<{ invite: Opened; lan: boolean }>();
  const asked = useRef(false);
  const opening = useRef(false);
  const off = lan !== undefined && !lan.enabled && !lan.fixed && !lan.error;
  useEffect(() => {
    if (!wanted || !off || asked.current) return;
    asked.current = true;
    setLan(client, true).catch((e: unknown) =>
      setError(t("lan.failed", { error: e instanceof Error ? e.message : String(e) })),
    );
  }, [wanted, off, client]);
  useExpiry(held?.invite.expiresMs);
  const live = held && Number(held.invite.expiresMs) > Date.now() ? held : undefined;
  const ready = lan !== undefined && (!off || error !== "");
  const stale = !live || live.lan !== lan?.enabled;
  useEffect(() => {
    if (!wanted || !ready || !stale || opening.current) return;
    opening.current = true;
    const served = !!lan?.enabled;
    opener
      .current(client)
      .then((invite) => setHeld({ invite, lan: served }))
      .catch((e: unknown) =>
        setError(t("devices.failed", { error: e instanceof Error ? e.message : String(e) })),
      )
      .finally(() => {
        opening.current = false;
      });
  }, [wanted, ready, stale, client, lan?.enabled]);
  return {
    links: live && phoneLinks(live.invite.links),
    expiresMs: live?.invite.expiresMs,
    id: live?.invite.id,
    problem: lan?.error || error,
  };
}

// PhoneCode is the QR code of the address chosen, the first by default;
// with choose, the addresses to choose among and when the invite expires.
function PhoneCode({
  phone,
  arrivals,
  chosen,
  onChoose,
  choose = false,
}: {
  phone: PhoneInviteState;
  arrivals: Device[];
  chosen: string | undefined;
  onChoose: (link: string) => void;
  choose?: boolean;
}) {
  const { links, expiresMs, problem } = phone;
  const side = choose ? 288 : 224;
  const scene = `${brandPalette} ${styles.scene} grid justify-items-center gap-2`;
  if (!links || links.length === 0)
    return (
      <div className={scene}>
        <DoodleBox width={side} height={side} radius={26} seed={6} draw>
          {!links && !problem ? (
            <InkDots />
          ) : (
            <PrivateError className={`${styles.nudge} px-4 text-center`}>
              {problem || t("devices.unreachable")}
            </PrivateError>
          )}
        </DoodleBox>
      </div>
    );
  const shown = chosen && links.includes(chosen) ? chosen : links[0]!;
  return (
    <div className={scene}>
      {choose && links.length > 1 && (
        <Select
          items={links.map((link) => ({ value: link, label: linkHost(link) }))}
          value={shown}
          onValueChange={(link) => link && onChoose(link)}
        >
          <SelectTrigger size="sm" aria-label={t("devices.address")} className="w-full">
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
      )}
      <DoodleBox width={side} height={side} radius={26} seed={6} draw>
        <div className={styles.fade}>
          <QrCode value={shown} size={side - 56} label={t("devices.qr")} />
        </div>
      </DoodleBox>
      <p className="text-muted-foreground text-xs">
        {choose ? t("devices.scan") : linkHost(shown)}
      </p>
      <DeviceArrivals devices={arrivals} />
      {choose && expiresMs !== undefined && (
        <p className="text-muted-foreground text-sm">
          {t("devices.expires", { when: clock(Number(expiresMs)) })}
        </p>
      )}
    </div>
  );
}
