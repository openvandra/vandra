import { removeShared, revokeShare, ShareState } from "@vandra/app";
import { lazy, useEffect, useMemo, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage, AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { GuestName } from "./GuestName.tsx";
import type { NodeModel } from "./nodeModels.ts";
import { PasteShare } from "./PasteShare.tsx";
import { ReviewRequest } from "./ReviewRequest.tsx";
import { routeHref, type SharingView } from "./route.ts";
import { SharingActivity } from "./SharingActivity.tsx";
import { SharedByMe, SharedWithMe } from "./SharingLists.tsx";
import { PersonStats } from "./SharingPersonStats.tsx";
import type { SharedRow } from "./sharedRows.ts";
import { shareHex, sharePersonKey } from "./sharing.ts";
import { forgetSharedEdits } from "./translationEdits.ts";

const SharingOverview = lazy(() =>
  import("./SharingOverview.tsx").then(({ SharingOverview }) => ({ default: SharingOverview })),
);

// sharingLabels are the names of the sharing page's parts, the area's
// sidebar's rows.
export const sharingLabels = {
  overview: "sharing.overview",
  "with-me": "sharing.withMe",
  "by-me": "sharing.byMe",
  reviews: "sharing.reviews",
  activity: "sharing.activity",
} as const;
export function SharingPage({
  models,
  incoming,
  person,
  view = "overview",
}: {
  models: Map<string, NodeModel>;
  incoming: SharedRow[];
  person?: string | undefined;
  view?: SharingView | "overview";
}) {
  const [now, setNow] = useState(Date.now);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 60_000);
    return () => clearInterval(timer);
  }, []);
  const shares = useMemo(
    () => [...models].flatMap(([node, m]) => m.shares.map((row) => ({ node, row }))),
    [models],
  );
  const audit = useMemo(
    () => [...models].flatMap(([node, m]) => m.audit.map((row) => ({ node, row }))),
    [models],
  );
  const reviews = [...models].flatMap(([node, m]) => m.reviews.map((row) => ({ node, row })));
  const mine = person ? shares.filter((s) => sharePersonKey(s.node, s.row) === person) : shares;
  const theirs = person
    ? incoming.filter((s) => s.shared.reach && shareHex(s.shared.reach.network) === person)
    : incoming;
  const grantee = shares.find((s) => sharePersonKey(s.node, s.row) === person)?.row;
  const personName =
    grantee?.granteeName || theirs[0]?.shared.grant?.sharer || person?.slice(0, 12);
  const masked = useMasking();
  const title = (node: string, id: string) =>
    masked
      ? "***"
      : models.get(node)?.sessions.find((s) => s.id === id)?.title ||
        shares.find((s) => s.node === node && s.row.session === id)?.row.title ||
        id;
  const act = async (action: () => Promise<void>) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await action();
    } catch (e) {
      setError(t("share.failed", { error: e instanceof Error ? e.message : String(e) }));
    } finally {
      setBusy(false);
    }
  };
  const byMe = (
    <SharedByMe
      shares={mine}
      now={now}
      busy={busy}
      onRevoke={(s) => void act(() => revokeShare(models.get(s.node)!.client, s.row.id))}
    />
  );
  const withMe = (
    <div className="grid gap-4">
      {!person && <PasteShare />}
      <SharedWithMe
        shares={theirs}
        busy={busy}
        onRemove={(s) =>
          void act(async () => {
            for (const node of s.nodes) {
              const model = models.get(node);
              if (model) {
                await removeShared(model.client, s.shared.id);
                forgetSharedEdits(s.shared);
              }
            }
          })
        }
      />
    </div>
  );
  const revokeAll = person && (
    <Button
      variant="outline"
      size="sm"
      disabled={
        busy ||
        !mine.some((s) => s.row.state === ShareState.ACTIVE || s.row.state === ShareState.PENDING)
      }
      onClick={() =>
        void act(async () => {
          for (const s of mine)
            if (s.row.state === ShareState.ACTIVE || s.row.state === ShareState.PENDING)
              await revokeShare(models.get(s.node)!.client, s.row.id);
        })
      }
    >
      {t("share.revokeAll")}
    </Button>
  );
  if (person)
    return (
      <>
        <AgentAppHeader />
        <AgentAppPage
          title={
            <GuestName
              name={personName || t("share.guest")}
              anonymous={grantee?.anonymous ?? false}
            />
          }
          back={{ href: routeHref({ kind: "sharing" }), label: t("sharing.title") }}
          actions={revokeAll}
        >
          {error && <PrivateError>{error}</PrivateError>}
          <PersonStats shares={mine} incoming={theirs} audit={audit} person={person} now={now} />
          {!person.startsWith("share:") && (
            <AgentAppProjectSection title={t("sharing.withMe")}>{withMe}</AgentAppProjectSection>
          )}
          <AgentAppProjectSection title={t("sharing.byMe")}>{byMe}</AgentAppProjectSection>
          <AgentAppProjectSection title={t("sharing.activity")}>
            <SharingActivity events={audit} shares={shares} person={person} title={title} />
          </AgentAppProjectSection>
        </AgentAppPage>
      </>
    );
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage title={view === "overview" ? t("sharing.title") : t(sharingLabels[view])}>
        {error && <PrivateError>{error}</PrivateError>}
        {view === "overview" ? (
          <SharingOverview shares={shares} incoming={incoming} audit={audit} now={now} />
        ) : view === "by-me" ? (
          byMe
        ) : view === "with-me" ? (
          withMe
        ) : view === "activity" ? (
          <SharingActivity events={audit} shares={shares} title={title} />
        ) : reviews.length ? (
          <div className="grid gap-6">
            {reviews
              .sort((a, b) => Number(a.row.atMs - b.row.atMs))
              .map(({ node, row }) => (
                <section key={`${node}:${row.id}`} className="grid gap-2">
                  <a
                    className="text-sm font-medium hover:underline"
                    href={routeHref({ kind: "conversation", id: row.session, node })}
                  >
                    {title(node, row.session)}
                  </a>
                  <ReviewRequest review={row} client={models.get(node)!.client} />
                </section>
              ))}
          </div>
        ) : (
          <EmptyNote label={t("sharing.noReviews")} />
        )}
      </AgentAppPage>
    </>
  );
}
