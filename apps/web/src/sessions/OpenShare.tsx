import { isKeywireError, validName } from "@bowl42/keywire";
import type { Remote } from "@bowl42/keywire/state";
import { UserIcon } from "@hugeicons/core-free-icons";
import { useEffect, useRef, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import type { Device } from "../node/device.ts";
import styles from "../shared/BrandMark.module.css";
import doodle from "../shared/Doodle.module.css";
import { brandPalette, DoodleBox, Tie } from "../shared/Doodle.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { useLetIn } from "../shared/useLetIn.ts";
import { useOwnIcon } from "../shared/useOwnIcon.ts";
import { useWaitPhase } from "../shared/useWaitPhase.ts";
import { AnonymousShareLimitError, anonymousShares } from "./anonymousShares.ts";
import { Critter } from "./Critter.tsx";
import { GuestLabels, guestScope } from "./GuestLabels.tsx";
import { randomGuestName, savedGuestName } from "./guestDefaultName.ts";
import { OpenAnonymousInvite } from "./openAnonymous.ts";
import { OpenSharedInvite } from "./openShared.ts";
import { navigate } from "./route.ts";
import { ownShareUrl } from "./shareAddress.ts";
import { OutInTheRain, Rain } from "./Weather.tsx";

export function OpenShare({
  value,
  device,
  ownNode,
}: {
  value: string;
  device?: Device;
  ownNode?: Remote | undefined;
}) {
  const [opening] = useState(() => {
    try {
      return new OpenSharedInvite(value);
    } catch {
      return undefined;
    }
  });
  const [anonymous] = useState(() => {
    try {
      return new OpenAnonymousInvite(value);
    } catch {
      return undefined;
    }
  });
  const own = useOwnIcon();
  // Filled in, so that a guest may open at once and be told apart; the
  // name they gave before in this browser, once read, unless they typed.
  const [name, setName] = useState(() =>
    randomGuestName(crypto.getRandomValues(new Uint8Array(2))),
  );
  const typed = useRef(false);
  useEffect(() => {
    if (device) return;
    anonymousShares().then(
      (shares) => {
        const saved = savedGuestName(shares.map((s) => s.name));
        if (saved && !typed.current) setName(saved);
      },
      () => {},
    );
  }, [device]);
  const [useOwn, setUseOwn] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [opened, setOpened] = useState<string>();
  const motion = useWaitPhase(busy ? "pending" : opened ? "success" : error ? "failure" : "idle");
  const held = busy || !!opened || ["wait", "open", "exiting"].includes(motion);
  // Let in, the guest's umbrella opens before the conversation comes.
  const letIn = useLetIn(!!opened);
  useEffect(() => {
    if (opened && !letIn && (motion === "reveal" || motion === "ready"))
      navigate({ kind: "shared", id: opened });
  }, [opened, letIn, motion]);
  const view = opening?.view;
  const active = useRef<AbortController | undefined>(undefined);
  useEffect(() => () => active.current?.abort(), []);
  const open = async () => {
    if (!view || held || (device ? !ownNode : !validName(name))) return;
    setBusy(true);
    setError("");
    const abort = new AbortController();
    active.current = abort;
    try {
      const id = device
        ? await opening!.open(device, ownNode!, abort.signal)
        : await anonymous!.open(name, abort.signal);
      setOpened(id);
    } catch (error) {
      if (!abort.signal.aborted)
        setError(
          t(
            error instanceof AnonymousShareLimitError
              ? "guest.limit"
              : (device ? opening?.accepted : anonymous?.accepted)
                ? "guest.saveFailed"
                : isKeywireError(error, "refused") ||
                    isKeywireError(error, "busy") ||
                    isKeywireError(error, "share-ended")
                  ? isKeywireError(error, "busy")
                    ? "guest.busy"
                    : "guest.refused"
                  : "guest.unreachable",
          ),
        );
    } finally {
      if (!abort.signal.aborted) setBusy(false);
    }
  };
  if (!view)
    return (
      <main
        className={`${brandPalette} ${doodle.scene} flex min-h-dvh flex-col items-center justify-center gap-6 bg-background px-4 py-8`}
      >
        <div className={`${doodle.enter} flex flex-col items-center gap-6`}>
          <OutInTheRain icon={own} />
          <p role="alert" className="text-center">
            {t("guest.refused")}
          </p>
        </div>
      </main>
    );
  const tied = !!opened;
  return (
    <main
      className={`${brandPalette} ${doodle.scene} ${styles.reveal} flex min-h-dvh flex-col items-center justify-center bg-background px-4 py-8`}
    >
      <div className={`${doodle.enter} flex w-full max-w-sm flex-col items-center gap-6`}>
        <div className="flex items-end justify-center gap-3" role="status">
          <div className="flex w-24 flex-col items-center gap-1">
            <div className="relative">
              {!tied && <Rain top={-40} to={30} width={72} heavy={false} />}
              <div className={doodle.hop}>
                <div key={tied ? "in" : "out"} className={tied ? doodle.joy : ""}>
                  <Critter
                    id="guest"
                    mood={tied ? "happy" : "looking"}
                    size={72}
                    umbrella={tied}
                    icon={own}
                  />
                </div>
              </div>
            </div>
            <span aria-hidden="true" className="h-5" />
          </div>
          <div className="mb-12">
            <Tie width={72} tied={tied} live={busy} />
          </div>
          <div className="flex w-24 flex-col items-center gap-1">
            <div className={doodle.hop} style={{ animationDelay: "120ms" }}>
              <Critter id={view.grant.sharer} mood="happy" size={72} umbrella icon={UserIcon} />
            </div>
            <span className="max-w-full truncate font-medium text-sm">{view.grant.sharer}</span>
          </div>
        </div>
        <div className="flex w-full flex-col items-center gap-2 text-center">
          <p className="text-muted-foreground text-sm">
            {t("guest.shares", { name: view.grant.sharer })}
          </p>
          <DoodleBox width={288} height={84} seed={9} draw boil={busy}>
            <h1 className="line-clamp-2 px-6 font-medium text-lg">{view.grant.title}</h1>
          </DoodleBox>
          <div className="flex flex-wrap items-center justify-center gap-2">
            <GuestLabels
              showSharer={false}
              compact={false}
              sharer={view.grant.sharer}
              level={view.grant.level}
              expiresMs={view.grant.expiresMs}
            />
            <Badge variant="outline">{guestScope(view.grant.scope)}</Badge>
          </div>
          <div className="min-h-5">
            {error && motion === "failed" && (
              <FieldError key={error} role="alert" className={doodle.nudge}>
                {error}
              </FieldError>
            )}
          </div>
        </div>
        <div className="w-full">
          {device ? (
            <Button className="w-full" disabled={held || !ownNode} onClick={() => void open()}>
              {t(busy ? "guest.opening" : "guest.open")}
            </Button>
          ) : (
            <div className="grid w-full gap-3 text-left">
              {useOwn ? (
                <OpenOnOwn value={value} />
              ) : (
                <form
                  className="grid gap-3"
                  onSubmit={(event) => {
                    event.preventDefault();
                    void open();
                  }}
                >
                  <Field>
                    <FieldLabel htmlFor="guest-name">{t("guest.name")}</FieldLabel>
                    <Input
                      id="guest-name"
                      autoComplete="name"
                      onFocus={(event) => event.currentTarget.select()}
                      value={name}
                      disabled={held || anonymous?.accepted}
                      onChange={(event) => {
                        typed.current = true;
                        setName(event.target.value);
                      }}
                    />
                  </Field>
                  <Button type="submit" className="w-full" disabled={held || !validName(name)}>
                    {t(busy ? "guest.opening" : "guest.open")}
                  </Button>
                </form>
              )}
              {error === t("guest.limit") && (
                <Button variant="link" size="sm" onClick={() => navigate({ kind: "home" })}>
                  {t("guest.browserShares")}
                </Button>
              )}
              <Button variant="link" size="sm" disabled={held} onClick={() => setUseOwn(!useOwn)}>
                {t(useOwn ? "guest.useBrowser" : "guest.useOwn")}
              </Button>
            </div>
          )}
        </div>
      </div>
    </main>
  );
}

// The alternate path opens the same invite at the guest's own address.
function OpenOnOwn({ value }: { value: string }) {
  const [address, setAddress] = useState("");
  const url = ownShareUrl(address, value);
  return (
    <form
      className="grid w-full gap-3 text-left"
      onSubmit={(event) => {
        event.preventDefault();
        if (url) location.assign(url);
      }}
    >
      <Field>
        <FieldLabel htmlFor="own-vandra">{t("guest.ownAddress")}</FieldLabel>
        <Input
          id="own-vandra"
          inputMode="url"
          autoComplete="url"
          placeholder="vandra.example:7985"
          value={address}
          onChange={(event) => setAddress(event.target.value)}
        />
      </Field>
      <Button type="submit" className="w-full" disabled={!url}>
        {t("guest.openOnOwn")}
      </Button>
    </form>
  );
}
