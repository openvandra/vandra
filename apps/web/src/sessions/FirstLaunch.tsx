import { ComputerIcon, Link01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type ReactNode, useEffect, useRef, useState, useSyncExternalStore } from "react";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Field, FieldGroup, FieldLabel, FieldSeparator } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import { inviteOf, invitePeer } from "../node/invite.ts";
import { BrandWait } from "../shared/BrandWait.tsx";
import styles from "../shared/Doodle.module.css";
import { brandPalette, DoodleBox, DrawnMark, StepDots } from "../shared/Doodle.tsx";
import { Masked } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { computer, type Found, firstLaunch, LocalNetworkDenied } from "../shared/shell.ts";
import { useMessages } from "../shared/useMessages.ts";
import { useWaitPhase } from "../shared/useWaitPhase.ts";
import { networksOf } from "./foundNetworks.ts";
import { JoinScene } from "./JoinScene.tsx";
import { validateNetworkName } from "./networkName.ts";
import { peerName } from "./peerName.ts";
import { linkOfHash } from "./route.ts";
import { SetupStep, SetupSteps } from "./SetupSteps.tsx";
import { OutInTheRain } from "./Weather.tsx";

// notFoundAfter is how long a search finds nothing before the way to
// join without it is shown.
const notFoundAfter = 5000;

// lookEvery is the pause between searches of the local network.
const lookEvery = 1000;

// forgetAfter is how long a Node not heard again stays listed, so that one
// search missing it does not make it blink.
const forgetAfter = 10_000;

type Step =
  | { kind: "choose"; error?: string }
  | { kind: "starting" }
  | { kind: "complete" }
  | { kind: "blocked"; link: string; peer: string }
  | { kind: "joining"; peer: string; code?: string; signIn?: string; approved?: boolean };

// FirstLaunch is the macOS app's first page: start a new Network on this
// Mac, or join one found on the local network or by an invite link.
export function FirstLaunch() {
  useMessages();
  const [step, setStep] = useState<Step>({ kind: "choose" });
  // rejoining is this machine leaving its Network for another, as the
  // person chose: what it starts with, should the join fail, is the Network
  // it already has.
  const [rejoining] = useState(() => joinNow(location.hash) !== undefined);

  const [name, setName] = useState<string>();
  const [nameError, setNameError] = useState("");
  useEffect(() => {
    let live = true;
    void firstLaunch
      .name()
      .then((name) => {
        if (live) setName((current) => current ?? name);
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, []);
  const found = useFound(step.kind === "choose");
  const busy = step.kind === "starting" || step.kind === "joining";
  const motion = useWaitPhase(
    busy
      ? "pending"
      : step.kind === "complete"
        ? "success"
        : step.kind === "choose" && step.error
          ? "failure"
          : "idle",
  );
  const looking = useWaitPhase(step.kind === "choose" && found.length === 0 ? "pending" : "idle");
  const longLooking = useAfter(notFoundAfter, step.kind === "choose" && found.length === 0);
  const held = useRef<Step>({ kind: "starting" });
  if (busy) held.current = step;
  const shown =
    step.kind === "complete" || (!busy && ["wait", "exiting"].includes(motion))
      ? held.current
      : step;
  const opening = useRef(false);
  useEffect(() => {
    if (
      !opening.current &&
      step.kind === "complete" &&
      (motion === "reveal" || motion === "ready")
    ) {
      opening.current = true;
      void firstLaunch.open().catch((e: unknown) => {
        opening.current = false;
        setStep({ kind: "choose", error: message(e) });
      });
    }
  }, [step.kind, motion]);
  const start = async () => {
    const invalid = rejoining ? undefined : validateNetworkName(name ?? "");
    if (invalid) return setNameError(t(invalid));
    opening.current = false;
    setStep({ kind: "starting" });
    try {
      await firstLaunch.start(rejoining ? name || computer() : name!);
      await firstLaunch.node();
      setStep({ kind: "complete" });
    } catch (e) {
      setStep({ kind: "choose", error: message(e) });
    }
  };
  const [cancelled, setCancelled] = useState(false);
  const join = async (link: string, peer = peerName(link, found)) => {
    opening.current = false;
    setCancelled(false);
    setStep({ kind: "joining", peer });
    try {
      const prompt = await firstLaunch.join(link);
      const auth = prompt.startsWith("https://") ? { signIn: prompt } : { code: prompt };
      setStep({ kind: "joining", peer, ...auth });
      await firstLaunch.joined();
      setStep({ kind: "joining", peer, ...auth, approved: true });
      await firstLaunch.node();
      setStep({ kind: "complete" });
    } catch (e) {
      setStep((now) =>
        now.kind === "choose"
          ? now
          : e instanceof LocalNetworkDenied
            ? { kind: "blocked", link, peer }
            : { kind: "choose", error: t("first.failed", { error: message(e) }) },
      );
    }
  };
  // A link the app was opened with: an invite to join by, once asked; or
  // one to join by at once, as the app hands on when the person chose to
  // have this machine join from its workspace.
  const hash = useHash();
  const offered = inviteOf(linkOfHash(hash)) ? linkOfHash(hash) : undefined;
  const confirmed = joinNow(hash);
  const joinOnce = useRef(join);
  joinOnce.current = join;
  useEffect(() => {
    if (!confirmed) return;
    forget();
    void joinOnce.current(confirmed);
  }, [confirmed]);
  const cancel = () => {
    setCancelled(true);
    setStep({ kind: "choose" });
    void firstLaunch.cancel();
  };
  if (shown.kind === "starting" || shown.kind === "complete")
    return (
      <Stage step={1}>
        <div className={styles.turning}>
          <DrawnMark size={160} drawn />
        </div>
        <p className={`${styles.fade} text-muted-foreground text-sm`} role="status">
          {t("first.starting", { name: name ?? "", computer: computer() })}
        </p>
      </Stage>
    );
  if (shown.kind === "blocked")
    return (
      <Stage step={1}>
        <OutInTheRain icon={ComputerIcon} />
        <p className="text-muted-foreground text-sm" role="status">
          {t("first.localNetwork")}
        </p>
        <div className="flex flex-wrap justify-center gap-2">
          <Button variant="outline" onClick={() => void firstLaunch.localNetwork()}>
            {t("first.openSettings")}
          </Button>
          <Button onClick={() => void join(shown.link, shown.peer)}>{t("first.retry")}</Button>
        </div>
        <Button variant="ghost" onClick={() => setStep({ kind: "choose" })}>
          {t("first.cancel")}
        </Button>
      </Stage>
    );
  if (shown.kind === "joining")
    return (
      <Stage step={1}>
        <JoinScene
          icon={ComputerIcon}
          label={t("devices.here", { computer: computer() })}
          peer={{ id: shown.peer, name: shown.peer }}
          code={shown.code}
          approved={!!shown.approved}
        />
        {shown.signIn && !shown.approved && (
          <Button render={<a href={shown.signIn} target="_blank" rel="noreferrer" />}>
            {t("first.signInNode")}
          </Button>
        )}
        <p className="h-5 text-muted-foreground text-sm">
          {shown.approved ? (
            <span className={styles.tick}>{t("first.allowed")}</span>
          ) : (
            shown.code && (
              <span className={styles.fade}>{t("first.allowOn", { name: shown.peer })}</span>
            )
          )}
        </p>
        <Button
          variant="ghost"
          disabled={cancelled || shown.approved || step.kind === "complete"}
          onClick={cancel}
        >
          {t("first.cancel")}
        </Button>
      </Stage>
    );
  return (
    <Stage step={0}>
      <div className="flex flex-col items-center gap-4">
        <DrawnMark size={112} drawn />
        <span
          role="img"
          aria-label={t("app.title")}
          className={styles.tick}
          style={{ animationDelay: "550ms" }}
        >
          <img src="/wordmark-warm-black.svg" alt="" className="h-9 dark:hidden" />
          <img src="/wordmark-reversed.svg" alt="" className="hidden h-9 dark:block" />
        </span>
      </div>
      <div className="flex w-full max-w-sm flex-col gap-6">
        <form
          className="w-full"
          onSubmit={(event) => {
            event.preventDefault();
            void start();
          }}
        >
          <FieldGroup>
            {!rejoining && (
              <Field data-invalid={!!nameError}>
                <FieldLabel htmlFor="network-name">{t("network.name")}</FieldLabel>
                <Input
                  id="network-name"
                  autoComplete="name"
                  value={name ?? ""}
                  aria-invalid={!!nameError}
                  aria-describedby={nameError ? "network-name-error" : undefined}
                  onChange={(event) => {
                    setName(event.target.value);
                    setNameError("");
                  }}
                />
                {nameError && (
                  <FieldError id="network-name-error" className={styles.nudge}>
                    {nameError}
                  </FieldError>
                )}
              </Field>
            )}
            <Button
              type="submit"
              size="lg"
              className="w-full"
              variant={found.length ? "outline" : "default"}
            >
              {t(rejoining ? "first.keep" : "first.start", { computer: computer() })}
            </Button>
          </FieldGroup>
        </form>
        <FieldSeparator className="w-full">{t("first.join")}</FieldSeparator>
        {found.length ? (
          // One for each Network: joining any of its Nodes joins it.
          <ul className="flex flex-wrap justify-center gap-3">
            {networksOf(found).map((n, i) => (
              <li key={n.network} className={styles.pop}>
                <button
                  type="button"
                  title={n.nodes.map((f) => f.name).join("\n")}
                  className={`${styles.wiggles} flex w-32 flex-col items-center gap-1 rounded-lg outline-none focus-visible:ring-3 focus-visible:ring-ring/50`}
                  onClick={() => void join(n.node.link, n.node.name)}
                >
                  <DoodleBox width={128} height={84} seed={i + 7} draw className={styles.wiggle}>
                    <HugeiconsIcon icon={ComputerIcon} size={28} strokeWidth={2} />
                  </DoodleBox>
                  <span className="max-w-full truncate text-sm">
                    <Masked value={n.name} />
                  </span>
                </button>
              </li>
            ))}
          </ul>
        ) : (
          <div
            className="flex flex-col items-center gap-2 text-muted-foreground text-sm"
            role="status"
          >
            <BrandWait phase={looking} size={32} />
            {t("first.looking")}
          </div>
        )}
        {!found.length && longLooking && <NotFound />}
        <LinkField
          onJoin={(link) => void join(link)}
          onBad={() => setStep({ kind: "choose", error: t("first.badLink") })}
        />
        {shown.kind === "choose" && shown.error && (
          <FieldError key={shown.error} className={styles.nudge}>
            {shown.error}
          </FieldError>
        )}
      </div>
      <AlertDialog open={offered !== undefined} onOpenChange={(open) => !open && forget()}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("link.joinTitle")}</AlertDialogTitle>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("dialog.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                forget();
                if (offered) void join(offered);
              }}
            >
              {t("link.join")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Stage>
  );
}

// Stage is one step of the first launch, its place among the steps shown.
function Stage({ step, children }: { step: number; children: ReactNode }) {
  return (
    <div
      className={`${brandPalette} ${styles.scene} flex min-h-dvh flex-col items-center gap-8 bg-background px-4 py-8`}
    >
      <StepDots at={step} />
      <div
        key={step}
        className={`${styles.enter} flex w-full flex-1 flex-col items-center justify-center gap-8`}
      >
        {children}
      </div>
    </div>
  );
}

// NotFound is how to join when no Node is found nearby: by an invite link
// from a device already in the Network; or, on a Mac, by letting Vandra
// onto the local network.
function NotFound() {
  return (
    <div className={`${styles.fade} grid w-full gap-3 text-sm`}>
      <p className="text-muted-foreground">{t("first.notFound")}</p>
      <SetupSteps>
        <SetupStep n={1} title={t("first.notFoundOpen")} />
        <SetupStep n={2} title={t("first.notFoundCopy")} />
        <SetupStep n={3} title={t("first.notFoundPaste")} />
      </SetupSteps>
      {computer() === "Mac" && (
        <p className="flex flex-wrap items-center gap-2 text-muted-foreground">
          {t("first.notFoundLocal")}
          <Button variant="outline" size="sm" onClick={() => void firstLaunch.localNetwork()}>
            {t("first.openSettings")}
          </Button>
        </p>
      )}
    </div>
  );
}

// useAfter is whether active has held for ms, from when it last began.
function useAfter(ms: number, active: boolean): boolean {
  const [after, setAfter] = useState(false);
  useEffect(() => {
    setAfter(false);
    if (!active) return;
    const timer = setTimeout(() => setAfter(true), ms);
    return () => clearTimeout(timer);
  }, [ms, active]);
  return after;
}

function LinkField({ onJoin, onBad }: { onJoin: (link: string) => void; onBad: () => void }) {
  const [link, setLink] = useState("");
  const submit = () => {
    const trimmed = link.trim();
    if (inviteLink(trimmed)) onJoin(trimmed);
    else onBad();
  };
  return (
    <InputGroup>
      <InputGroupAddon>
        <HugeiconsIcon icon={Link01Icon} strokeWidth={2} />
      </InputGroupAddon>
      <InputGroupInput
        aria-label={t("first.link")}
        placeholder={t("first.linkPlaceholder")}
        value={link}
        onChange={(e) => setLink(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter" && link.trim()) submit();
        }}
      />
      <InputGroupAddon align="inline-end">
        <InputGroupButton disabled={!link.trim()} onClick={submit}>
          {t("first.joinLink")}
        </InputGroupButton>
      </InputGroupAddon>
    </InputGroup>
  );
}

// A Node can also join by signing in at the target’s HTTPS origin.
function inviteLink(value: string): boolean {
  if (invitePeer(value)) return true;
  if (!URL.canParse(value)) return false;
  const site = new URL(value);
  return (
    site.protocol === "https:" &&
    site.href === `${site.origin}/` &&
    !site.username &&
    !site.password
  );
}

// forget takes a link the app was opened with out of the page's address.
function forget() {
  history.replaceState(null, "", location.pathname);
  window.dispatchEvent(new HashChangeEvent("hashchange"));
}

// joinNow is the link the app asks to join by at once, in "#/join/<link>".
function joinNow(hash: string): string | undefined {
  const link = /^#\/join\/(.+)$/s.exec(hash)?.[1];
  try {
    return link && decodeURIComponent(link);
  } catch {
    return undefined;
  }
}

function useHash(): string {
  return useSyncExternalStore(
    (changed) => {
      window.addEventListener("hashchange", changed);
      return () => window.removeEventListener("hashchange", changed);
    },
    () => location.hash,
  );
}

// useFound searches the local network again and again while active.
function useFound(active: boolean): Found[] {
  const [found, setFound] = useState<Found[]>([]);
  useEffect(() => {
    if (!active) return;
    let live = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const heard = new Map<string, { found: Found; at: number }>();
    const look = async () => {
      try {
        const now = Date.now();
        for (const f of await firstLaunch.discover()) heard.set(f.key, { found: f, at: now });
        for (const [key, h] of heard) if (now - h.at > forgetAfter) heard.delete(key);
        if (live)
          setFound(
            [...heard.values()]
              .map((h) => h.found)
              .sort((a, b) => a.name.localeCompare(b.name) || a.key.localeCompare(b.key)),
          );
      } catch {
        // A failed search leaves the last one shown; the next may answer.
      }
      if (live) timer = setTimeout(() => void look(), lookEvery);
    };
    void look();
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [active]);
  return found;
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}
