import type { Remote } from "@bowl42/keywire/state";
import { ComputerIcon, SmartPhone01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { DEVICES, decodeDevice } from "@vandra/app";
import { type FormEvent, useEffect, useRef, useState } from "react";
import { QrCode } from "@/components/qr-code";
import { Button } from "@/components/ui/button";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemFooter,
  ItemTitle,
} from "@/components/ui/item";
import { streamsOf } from "../node/streams.ts";
import styles from "../shared/Doodle.module.css";
import { brandPalette, DoodleBox, InkDots, StepDots } from "../shared/Doodle.tsx";
import { focusOnOpen } from "../shared/focusOnOpen.ts";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { nodeIcon } from "../shared/nodeIcon.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { computer } from "../shared/shell.ts";
import { type Arrival, arrived, present } from "./arrivals.ts";
import { Critter } from "./Critter.tsx";
import { usePhoneInvite } from "./PhoneInvite.tsx";
import { urlHost, validateRelay } from "./relays.ts";
import { useRelays } from "./useRelays.ts";

// DevicesStep ends the first launch: this machine under its umbrella, the
// code a phone scans to join it, and each device that joins hopping in
// beside it; and a relay, to reach it from anywhere.
export function DevicesStep({
  client,
  machines,
  step,
  onDone,
}: {
  client: Remote;
  // machines are the other machines in this Node's Network.
  machines: { key: string; name: string }[];
  step: number;
  onDone: () => void;
}) {
  const phone = usePhoneInvite(client, true);
  const masked = useMasking();
  const joined = useJoined(client, machines);
  return (
    <div
      className={`${brandPalette} ${styles.scene} relative flex min-h-dvh flex-col items-center gap-8 overflow-auto bg-background px-4 py-8`}
    >
      <StepDots at={step} />
      <div
        className={`${styles.enter} flex w-full flex-1 flex-col items-center justify-center gap-8`}
      >
        <ul className="flex flex-wrap items-end justify-center gap-x-6 gap-y-4" role="status">
          <li className="flex w-28 flex-col items-center gap-1">
            <div className={styles.hop}>
              <Critter id="here" mood="happy" size={80} umbrella icon={ComputerIcon} />
            </div>
            <span className="font-semibold text-sm">
              {t("devices.here", { computer: masked ? "***" : computer() })}
            </span>
          </li>
          {joined.map((d) => (
            <li key={d.key} className="flex w-28 flex-col items-center gap-1">
              <div className={styles.hop}>
                <Critter
                  id={d.key}
                  mood="happy"
                  size={64}
                  umbrella
                  icon={d.machine ? ComputerIcon : nodeIcon(d.os, SmartPhone01Icon)}
                />
              </div>
              <span className={`${styles.tick} max-w-full truncate font-semibold text-sm`}>
                <Masked value={d.name} />
              </span>
            </li>
          ))}
          {joined.length === 0 && (
            <li
              className={`${styles.fade} flex w-28 flex-col items-center gap-1 opacity-40`}
              style={{ animationDelay: "500ms" }}
            >
              <Critter id="phone" mood="asleep" size={64} icon={SmartPhone01Icon} />
              <span className="text-sm">{t("devices.yourPhone")}</span>
            </li>
          )}
        </ul>
        <div className="flex flex-col items-center gap-2">
          <DoodleBox width={176} height={176} radius={22} seed={6} draw>
            {masked ? (
              "***"
            ) : phone.links?.[0] ? (
              <div className={styles.fade} style={{ animationDelay: "500ms" }}>
                <QrCode value={phone.links[0]} size={136} label={t("devices.qr")} />
              </div>
            ) : phone.problem || phone.links ? (
              <FieldError className="px-4 text-center">
                {phone.problem || t("devices.unreachable")}
              </FieldError>
            ) : (
              <InkDots />
            )}
          </DoodleBox>
          <p className="flex items-center gap-2 text-muted-foreground text-sm">
            <HugeiconsIcon icon={SmartPhone01Icon} size={16} strokeWidth={2} />
            {t("devices.scanSameWifi")}
          </p>
        </div>
        <Relay client={client} />
        <div key={joined.length ? "done" : "later"} className={joined.length ? styles.joy : ""}>
          <Button onClick={onDone}>{t(joined.length ? "devices.done" : "devices.later")}</Button>
        </div>
      </div>
    </div>
  );
}

// Relay is one row: the relay this Node is reached through, or a field to
// add one.
function Relay({ client }: { client: Remote }) {
  const { relays, error, busy, save } = useRelays(client);
  const [adding, setAdding] = useState(false);
  const [url, setUrl] = useState("");
  const [invalid, setInvalid] = useState<ReturnType<typeof validateRelay>>();
  const urls = relays?.urls ?? [];
  const add = async (event: FormEvent) => {
    event.preventDefault();
    const value = url.trim();
    const validation = validateRelay(value, urls);
    setInvalid(validation);
    if (!validation && (await save([...urls, value]))) setAdding(false);
  };
  return (
    <Item variant="outline" size="sm" className="max-w-sm">
      <ItemContent className="min-w-0">
        <ItemTitle>{t("devices.anywhere")}</ItemTitle>
        <ItemDescription className="truncate">
          {urls.length ? (
            <span key={urls[0]} className={`${styles.tick} max-w-full truncate align-top`}>
              {urlHost(urls[0]!)}
            </span>
          ) : (
            t("devices.throughRelay")
          )}
        </ItemDescription>
      </ItemContent>
      {!urls.length && !adding && (
        <ItemActions>
          <Button
            variant="outline"
            size="sm"
            disabled={!relays || relays.fixed}
            onClick={() => setAdding(true)}
          >
            {t("devices.addRelay")}
          </Button>
        </ItemActions>
      )}
      {adding && (
        <ItemFooter>
          <form className="w-full" onSubmit={(e) => void add(e)}>
            <InputGroup>
              <InputGroupInput
                autoFocus={focusOnOpen()}
                aria-label={t("relay.url")}
                placeholder="wss://"
                value={url}
                aria-invalid={!!invalid}
                onChange={(e) => {
                  setUrl(e.target.value);
                  setInvalid(undefined);
                }}
              />
              <InputGroupAddon align="inline-end">
                <InputGroupButton type="submit" disabled={busy || !url.trim()}>
                  {t("relay.add")}
                </InputGroupButton>
              </InputGroupAddon>
            </InputGroup>
          </form>
        </ItemFooter>
      )}
      {(invalid || error) && (
        <ItemFooter>
          <FieldError>{invalid ? t(invalid) : error}</FieldError>
        </ItemFooter>
      )}
    </Item>
  );
}

// useJoined is the machines and devices that joined since this step opened,
// in the order they came.
function useJoined(client: Remote, machines: { key: string; name: string }[]): Arrival[] {
  const [devices, setDevices] = useState<ReturnType<typeof decodeDevice>[]>();
  const [joined, setJoined] = useState<Arrival[]>([]);
  const known = useRef<Set<string>>(undefined);
  useEffect(() => {
    const mirror = streamsOf(client).mirror(DEVICES, () => {
      if (mirror.synced) setDevices([...mirror.rows()].map((r) => decodeDevice(r.data)));
    });
    return () => mirror.close();
  }, [client]);
  useEffect(() => {
    if (!devices) return;
    const now = present(machines, devices);
    const added = arrived(known.current, now);
    known.current = new Set([...(known.current ?? []), ...now.map((a) => a.key)]);
    if (added.length) setJoined((was) => [...was, ...added]);
  }, [machines, devices]);
  return joined;
}
