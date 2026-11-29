import { useEffect, useState } from "react";
import { AgentApp, AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppAreaSidebar } from "@/components/agent-app/agent-app-sidebar";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Empty, EmptyDescription, EmptyHeader } from "@/components/ui/empty";
import { Spinner } from "@/components/ui/spinner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { FoldProvider } from "@/hooks/use-fold";
import styles from "../shared/BrandMark.module.css";
import { t } from "../shared/messages.ts";
import { SidebarEdge } from "../shared/SidebarEdge.tsx";
import {
  type AnonymousShare,
  anonymousShares,
  loadAnonymousShare,
  removeAnonymousShare,
} from "./anonymousShares.ts";
import { GuestConversation } from "./GuestConversation.tsx";
import { GuestConnections } from "./guestConnection.ts";
import { shareId } from "./guestModel.ts";
import type { Knock } from "./PasswordEntry.tsx";
import { navigate, routeHref } from "./route.ts";
import { ShareEnded } from "./ShareEnded.tsx";
import { Unpaired } from "./Unpaired.tsx";

export function AnonymousWorkspace({
  id,
  pairingError,
  refused,
  link,
  pairedBy,
  onKnock,
}: {
  id?: string | undefined;
  pairingError?: string | undefined;
  refused?: boolean | undefined;
  link?: string | undefined;
  pairedBy?: string | undefined;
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
    opened?.guests.close();
    navigate({ kind: "home" });
  };
  if (loaded && !error && !id && !shares.length)
    return (
      <Unpaired
        error={pairingError}
        refused={refused}
        link={link}
        pairedBy={pairedBy}
        onKnock={onKnock}
      />
    );
  return (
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
                      label: shared.grant?.title || t("guest.shared"),
                      current: shareId(shared.id) === id,
                      href: routeHref({ kind: "shared", id: shareId(shared.id) }),
                    })),
                  },
                ]}
              />
            }
          >
            {error && (
              <Alert variant="destructive">
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}
            {!loaded ? (
              <Empty>
                <Spinner />
              </Empty>
            ) : opened ? (
              <GuestConversation
                key={id}
                shared={opened.saved.shared}
                guests={opened.guests}
                onRemove={remove}
              />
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
                            ? t("pair.failed", { error: pairingError })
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
  );
}
