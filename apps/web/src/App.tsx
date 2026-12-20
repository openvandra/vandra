import {
  lazy,
  type ReactNode,
  Suspense,
  useCallback,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { Button } from "@/components/ui/button";
import { Empty } from "@/components/ui/empty";
import { TooltipProvider } from "@/components/ui/tooltip";
import type { LostStanding } from "./node/connect.ts";
import { type Device, publicKeyHex } from "./node/device.ts";
import type { NearbyNode } from "./node/nearby.ts";
import { Nodes } from "./node/nodes.ts";
import { forgetDevice } from "./node/roster.ts";
import { knock, type Phase, setUp } from "./node/setup.ts";
import { AnonymousWorkspace } from "./sessions/AnonymousWorkspace.tsx";
import { Critter } from "./sessions/Critter.tsx";
import { GuestConnections } from "./sessions/guestConnection.ts";
import { HomeScreenFirst } from "./sessions/HomeScreenFirst.tsx";
import { welcomeHandoff } from "./sessions/handoffWelcome.ts";
import { JoinScene } from "./sessions/JoinScene.tsx";
import { OpenShare } from "./sessions/OpenShare.tsx";
import { linkOfHash, navigate, useRoute } from "./sessions/route.ts";
import { useShareEntry } from "./sessions/useShareEntry.ts";
import { OutInTheRain } from "./sessions/Weather.tsx";
import styles from "./shared/BrandMark.module.css";
import { BrandWait } from "./shared/BrandWait.tsx";
import doodle from "./shared/Doodle.module.css";
import { brandPalette } from "./shared/Doodle.tsx";
import { useMasking } from "./shared/Masked.tsx";
import { privateText } from "./shared/masking.ts";
import { t } from "./shared/messages.ts";
import { PairAgain, PairAgainContext } from "./shared/PairAgain.tsx";
import { firstLaunch, reportView } from "./shared/shell.ts";
import { useLetIn } from "./shared/useLetIn.ts";
import { useMessages } from "./shared/useMessages.ts";
import { useOwnIcon } from "./shared/useOwnIcon.ts";
import { useWaitPhase } from "./shared/useWaitPhase.ts";
import type { WaitPhase } from "./shared/waitPhase.ts";

const Workspace = lazy(() =>
  import("./sessions/Workspace.tsx").then(({ Workspace }) => ({
    default: Workspace,
  })),
);

export function App() {
  useMessages();
  const shareEntry = useShareEntry();
  const route = useRoute();
  const [phase, setPhase] = useState<Phase>({ kind: "loading" });
  const pending = phase.kind === "loading" || phase.kind === "pairing";
  const lastPending = useRef<Extract<Phase, { kind: "loading" | "pairing" }>>({ kind: "loading" });
  if (pending) lastPending.current = phase;
  const motion = useWaitPhase(pending ? "pending" : phase.kind === "ready" ? "success" : "failure");
  const letIn = useLetIn(
    phase.kind === "ready" && lastPending.current.kind === "pairing" && !!lastPending.current.code,
  );
  const lost = useCallback((kind: LostStanding) => {
    setPhase({ kind });
    if (kind === "revoked") void forgetDevice().catch(console.error);
  }, []);
  // knocking is the name of the Node this browser knocks on, if it does.
  const [knocking, setKnocking] = useState<string>();
  // With the Node's password, the page asking stays until it is let in.
  const onKnock = useCallback(async (node: NearbyNode, password?: string) => {
    if (!password) setKnocking(node.name);
    const phase = await knock(
      node,
      (code) => setPhase(code ? { kind: "pairing", code } : { kind: "pairing" }),
      password,
    );
    setPhase(phase);
    return phase;
  }, []);
  // Pairing again keeps the saved device: only another pairing takes its
  // place, and a reload before then opens it again. The apps' device is
  // their Node's, which pairs it.
  const pairAgain = useCallback(() => {
    navigate({ kind: "home" }, true);
    setPhase({ kind: "unpaired" });
  }, []);
  useEffect(() => {
    reportView(phase.kind === "ready" ? "workspace" : "setup");
  }, [phase.kind]);
  useEffect(() => {
    if (phase.kind === "ready" && phase.handedOff) welcomeHandoff();
  }, [phase]);
  useEffect(() => {
    void setUp((code) => setPhase(code ? { kind: "pairing", code } : { kind: "pairing" })).then(
      setPhase,
    );
  }, []);
  if (
    pending ||
    letIn ||
    motion === "wait" ||
    motion === "open" ||
    motion === "exiting" ||
    (phase.kind === "ready" && motion === "hidden")
  ) {
    const held = lastPending.current;
    return held.kind === "pairing" ? (
      <WaitingForApproval code={held.code} on={knocking} motion={motion} letIn={letIn} />
    ) : (
      <StartupWait phase={motion} />
    );
  }
  if (shareEntry !== undefined && phase.kind !== "ready")
    return <OpenShare key={shareEntry} value={shareEntry} />;
  if (phase.kind === "unpaired" || (phase.kind !== "ready" && route.kind === "shared"))
    return (
      <AnonymousWorkspace
        id={route.kind === "shared" ? route.id : undefined}
        pairingError={phase.kind === "unpaired" ? phase.error : undefined}
        refused={phase.kind === "unpaired" && phase.refused}
        link={phase.kind === "unpaired" ? linkOfHash(location.hash) : undefined}
        pairedBy={phase.kind === "unpaired" ? phase.relay : undefined}
        offered={phase.kind === "unpaired" ? phase.offered : undefined}
        onKnock={onKnock}
      />
    );
  return (
    <PairAgainContext value={firstLaunch.available() ? undefined : pairAgain}>
      <Paired phase={phase} onPhase={setPhase} onStanding={lost} shareEntry={shareEntry} />
    </PairAgainContext>
  );
}

function Paired({
  phase,
  onPhase,
  onStanding,
  shareEntry,
}: {
  phase: Phase;
  onPhase: (phase: Phase) => void;
  onStanding: (status: LostStanding) => void;
  shareEntry: string | undefined;
}) {
  switch (phase.kind) {
    case "not-approved":
    case "revoked":
    case "expired":
      return (
        <Notice text={t(noticeText[phase.kind])}>
          <PairAgain />
        </Notice>
      );
    case "load-failed":
      // Reading the device again on reload, as WebKit's storage needs.
      return (
        <Notice text={t("app.openFailed")}>
          <Button onClick={() => location.reload()}>{t("pair.retry")}</Button>
        </Notice>
      );
    case "save-failed":
      return <SaveFailed phase={phase} onPhase={onPhase} />;
    case "home-screen":
      return <HomeScreenFirst phase={phase} onPhase={onPhase} />;
    case "ready":
      return <Connected device={phase.device} onStanding={onStanding} shareEntry={shareEntry} />;
  }
}

const noticeText = {
  "not-approved": "pair.notApproved",
  revoked: "pair.removed",
  expired: "pair.expired",
} as const;

function StartupWait({ phase }: { phase: WaitPhase }) {
  return (
    <Empty className="min-h-dvh" role="status" aria-label={t("app.title")}>
      <BrandWait phase={phase === "hidden" ? "wait" : phase} />
    </Empty>
  );
}

// SaveFailed is a device let in that could not keep its key: it holds its
// umbrella, but looks unhappy until it is saved.
function SaveFailed({
  phase,
  onPhase,
}: {
  phase: Extract<Phase, { kind: "save-failed" }>;
  onPhase: (phase: Phase) => void;
}) {
  const masked = useMasking();
  const [saving, setSaving] = useState(false);
  async function retry() {
    setSaving(true);
    try {
      onPhase(await phase.retry());
    } finally {
      setSaving(false);
    }
  }
  const own = useOwnIcon();
  return (
    <div
      className={`${brandPalette} ${doodle.scene} flex min-h-dvh flex-col items-center justify-center gap-6 bg-background px-4 py-8`}
    >
      <div className={`${doodle.enter} flex flex-col items-center gap-6`}>
        <Critter id="here" mood="sad" size={88} umbrella icon={own} />
        <p className="max-w-sm text-center text-muted-foreground text-sm" role="status">
          {privateText(t("pair.saveFailed", { error: phase.error }), masked)}
        </p>
        <Button disabled={saving} onClick={() => void retry()}>
          {t("pair.retry")}
        </Button>
      </div>
    </div>
  );
}

// WaitingForApproval is this device asking to join, its code shown until
// a paired device allows it, or, knocking on the Node named on, until it is
// typed there; allowed, it puts up its umbrella as it goes in.
function WaitingForApproval({
  code,
  on,
  motion,
  letIn,
}: {
  code: string | undefined;
  on: string | undefined;
  motion: WaitPhase;
  letIn: boolean;
}) {
  const own = useOwnIcon();
  return (
    <div
      className={`${brandPalette} ${doodle.scene} ${motion === "exiting" && !letIn ? styles.exit : ""} flex min-h-dvh flex-col items-center justify-center gap-6 bg-background px-4 py-8`}
    >
      <div className={`${doodle.enter} flex flex-col items-center gap-6`}>
        <JoinScene
          icon={own}
          peer={{ id: "node" }}
          code={code}
          approved={letIn || motion === "open" || motion === "exiting"}
        />
        <div className="flex flex-col items-center gap-1 text-center">
          <h1 className="font-semibold">{t(code ? "pair.waiting" : "pair.pairing")}</h1>
          {code && (
            <p className="text-muted-foreground text-sm">
              {on ? t("first.allowOn", { name: on }) : t("pair.approve")}
            </p>
          )}
        </div>
      </div>
    </div>
  );
}

// Notice is a device that could not get in, out in the rain.
function Notice({ text, children }: { text: string; children?: ReactNode }) {
  const own = useOwnIcon();
  return (
    <div
      className={`${brandPalette} ${doodle.scene} flex min-h-dvh flex-col items-center justify-center gap-6 bg-background px-4 py-8`}
    >
      <div className={`${doodle.enter} flex flex-col items-center gap-6`}>
        <OutInTheRain icon={own} />
        <p className="text-muted-foreground text-sm" role="status">
          {text}
        </p>
        {children}
      </div>
    </div>
  );
}

function Connected({
  device,
  onStanding,
  shareEntry,
}: {
  shareEntry: string | undefined;
  device: Device;
  onStanding: (status: LostStanding) => void;
}) {
  const [nodes, setNodes] = useState<Nodes>();
  const [opened, setOpened] = useState(false);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    const runtime = new Nodes(device, onStanding);
    setNodes(runtime);
    setOpened(false);
    setFailed(false);
    // A Network that does not open, as when the browser's storage fails,
    // says so rather than leaving no machines.
    void runtime.ready.then(
      () => setOpened(true),
      (error: unknown) => {
        console.error(error);
        setFailed(true);
      },
    );
    return () => {
      runtime.close();
    };
  }, [device, onStanding]);
  if (failed)
    return (
      <Notice text={t("app.openFailed")}>
        <PairAgain />
      </Notice>
    );
  return (
    nodes && (
      <ConnectedWorkspace
        nodes={nodes}
        opened={opened}
        device={device}
        ownKey={publicKeyHex(device)}
        shareEntry={shareEntry}
      />
    )
  );
}

function ConnectedWorkspace({
  nodes,
  opened,
  device,
  ownKey,
  shareEntry,
}: {
  nodes: Nodes;
  // opened says the Network has opened: no machines then are none at all.
  opened: boolean;
  device: Device;
  ownKey: string;
  shareEntry: string | undefined;
}) {
  const [guests] = useState(() => new GuestConnections(device));
  useEffect(() => () => guests.close(), [guests]);
  const clients = useSyncExternalStore(nodes.subscribe, nodes.snapshot);
  if (clients.length === 0)
    return (
      opened && (
        <Notice text={t("pair.noMachines")}>
          <PairAgain />
        </Notice>
      )
    );
  if (shareEntry !== undefined)
    return (
      <OpenShare
        key={shareEntry}
        value={shareEntry}
        device={device}
        ownNode={(clients.find((n) => n.entry.state === "connected") ?? clients[0])?.client}
      />
    );
  return (
    <Suspense fallback={<StartupWait phase="wait" />}>
      <div className={styles.reveal}>
        <TooltipProvider>
          <Workspace
            guests={guests}
            network={device.network}
            nodes={clients}
            entryKey={nodes.entryKey}
            ownKey={ownKey}
            networkName={nodes.networkName()}
          />
        </TooltipProvider>
      </div>
    </Suspense>
  );
}
