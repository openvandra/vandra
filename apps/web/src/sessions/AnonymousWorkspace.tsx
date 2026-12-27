import { lazy, Suspense, useEffect, useState } from "react";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Empty, EmptyDescription, EmptyHeader } from "@/components/ui/empty";
import { Spinner } from "@/components/ui/spinner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { FoldProvider } from "@/hooks/use-fold";
import type { NearbyNode } from "../node/nearby.ts";
import styles from "../shared/BrandMark.module.css";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { SidebarEdge } from "../shared/SidebarEdge.tsx";
import {
  type AnonymousShare,
  anonymousShares,
  loadAnonymousShare,
  removeAnonymousShare,
} from "./anonymousShares.ts";
import { GuestConnections } from "./guestConnection.ts";
import { shareId } from "./guestModel.ts";
import type { Knock } from "./PasswordEntry.tsx";
import { navigate, routeHref } from "./route.ts";
import { ShareEnded } from "./ShareEnded.tsx";
import { forgetSharedEdits } from "./translationEdits.ts";
import { Unpaired } from "./Unpaired.tsx";

const AgentApp = lazy(() =>
  import("@/components/agent-app/agent-app").then(({ AgentApp }) => ({ default: AgentApp })),
);
const AgentAppHeader = lazy(() =>
  import("@/components/agent-app/agent-app").then(({ AgentAppHeader }) => ({
    default: AgentAppHeader,
  })),
);
const AgentAppAreaSidebar = lazy(() =>
  import("@/components/agent-app/agent-app-sidebar").then(({ AgentAppAreaSidebar }) => ({
    default: AgentAppAreaSidebar,
  })),
);
const GuestConversation = lazy(() =>
  import("./GuestConversation.tsx").then(({ GuestConversation }) => ({
    default: GuestConversation,
  })),
);

export function AnonymousWorkspace({
  id,
  pairingError,
  refused,
  link,
  pairedBy,
  offered,
  onKnock,
}: {
  id?: string | undefined;
  pairingError?: string | undefined;
  refused?: boolean | undefined;
  link?: string | undefined;
  pairedBy?: string | undefined;
  offered?: NearbyNode | undefined;
  onKnock: Knock;
}) {
  const [shares, setShares] = useState<AnonymousShare[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [opened, setOpened] = useState<{
    saved: AnonymousShare;
    guests: GuestConnections;
  }>();
  useEffect(() => {
    let active = true;
    let guests: GuestConnections | undefined;
    setLoaded(false);
    setOpened(undefined);
    setError("");
    void (async () => {
      try {
        const rows = await anonymousShares();
        const saved = id ? await loadAnonymousShare(id) : undefined;
        if (!active) return;
        setShares(rows);
        if (saved) {
          guests = new GuestConnections(saved.identity);
          setOpened({ saved, guests });
        }
      } catch {
        if (active) setError(t("guest.storageFailed"));
      } finally {
        if (active) setLoaded(true);
      }
    })();
    return () => {
      active = false;
      guests?.close();
    };
  }, [id]);
  const remove = async () => {
    if (!id) return;
    await removeAnonymousShare(id);
    if (opened) forgetSharedEdits(opened.saved.shared);
    opened?.guests.close();
    navigate({ kind: "home" });
  };
  const loading = (
    <Empty>
      <Spinner />
    </Empty>
  );
  const masked = useMasking();
  if (!loaded) return loading;
  if (!error && !id && !shares.length)
    return (
      <Unpaired
        error={pairingError}
        refused={refused}
        link={link}
        pairedBy={pairedBy}
        offered={offered}
        onKnock={onKnock}
      />
    );
  return (
    <Suspense fallback={loading}>
      <div className={styles.reveal}>
        <TooltipProvider>
          <FoldProvider>
            <SidebarEdge />
            <AgentApp
              sidebar={
                <AgentAppAreaSidebar
                  header={t("guest.browserShares")}
                  sections={[
                    {
                      id: "shares",
                      items: shares.map(({ shared }) => ({
                        id: shareId(shared.id),
                        label: masked ? "***" : shared.grant?.title || t("guest.shared"),
                        current: shareId(shared.id) === id,
                        href: routeHref({ kind: "shared", id: shareId(shared.id) }),
                      })),
                    },
                  ]}
                />
              }
            >
              {error && (
                <Alert variant="destructive" className="min-w-0">
                  <AlertDescription className="min-w-0 wrap-anywhere">
                    {privateText(error, masked)}
                  </AlertDescription>
                </Alert>
              )}
              {opened ? (
                <Suspense fallback={loading}>
                  <GuestConversation
                    key={id}
                    shared={opened.saved.shared}
                    guests={opened.guests}
                    onRemove={remove}
                  />
                </Suspense>
              ) : (
                <>
                  <AgentAppHeader title={t("guest.browserShares")} />
                  {id ? (
                    <ShareEnded />
                  ) : (
                    <Empty>
                      <EmptyHeader>
                        <EmptyDescription>
                          {shares.length
                            ? t("guest.choose")
                            : pairingError
                              ? t("pair.failed", { error: privateText(pairingError, masked) })
                              : t("pair.needed")}
                        </EmptyDescription>
                      </EmptyHeader>
                    </Empty>
                  )}
                </>
              )}
            </AgentApp>
          </FoldProvider>
        </TooltipProvider>
      </div>
    </Suspense>
  );
}
