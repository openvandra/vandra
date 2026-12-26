import { FileDiffIcon, GitBranchIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import {
  ChangeScope,
  type Changes,
  followEvents,
  listChanges,
  type Session,
  SessionState,
} from "@vandra/app";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { BrowserPage } from "@/components/browser";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader } from "@/components/ui/empty";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "../shared/messages.ts";
import { PrivateErrorText } from "../shared/PrivateError.tsx";
import { LinesSkeleton } from "../shared/Skeletons.tsx";
import { useMessageLocale } from "../shared/useMessages.ts";
import { useOpenPages, useShow, useUpdatePage } from "./preview.tsx";

// While a turn runs, the changes are looked at this often, if shown.
const watchEvery = 4000;

interface Loaded {
  changes?: Changes;
  error?: string;
}

type ChangesClient = Pick<Remote, "query"> & Partial<Pick<Remote, "feed" | "remove">>;

// useChanges keeps what session's directory changed in scope: asked again
// when a turn ends, when the page comes back into view, and while a turn
// runs if watching.
function useChanges(
  client: ChangesClient,
  session: Session,
  scope: ChangeScope,
  watching: boolean,
) {
  const [loaded, setLoaded] = useState<Loaded>({});
  const running = session.state !== SessionState.IDLE;
  const hasFeed = typeof client.feed === "function" && typeof client.remove === "function";
  // Only the answer to the latest ask is kept.
  const asked = useRef(0);
  const refresh = useCallback(() => {
    const n = ++asked.current;
    listChanges(client, session.id, scope).then(
      (changes) => n === asked.current && setLoaded({ changes }),
      (error: unknown) => n === asked.current && setLoaded((l) => ({ ...l, error: String(error) })),
    );
  }, [client, session.id, scope]);
  useEffect(() => {
    refresh();
    return () => {
      asked.current++;
    };
  }, [refresh]);
  // Refresh on turn.ended via the events feed for member clients; guests
  // cannot read the feed and fall back to watching running -> idle.
  useEffect(() => {
    if (!hasFeed || !client.feed || !client.remove) return;
    return followEvents(
      { feed: client.feed.bind(client), remove: client.remove.bind(client) },
      (e) => {
        if (e.session === session.id && e.payload.case === "turnEnded") refresh();
      },
      refresh,
    );
  }, [client, hasFeed, session.id, refresh]);
  const wasRunning = useRef(running);
  useEffect(() => {
    if (!hasFeed && wasRunning.current && !running) refresh();
    wasRunning.current = running;
  }, [hasFeed, running, refresh]);
  useEffect(() => {
    const seen = () => document.visibilityState === "visible" && refresh();
    document.addEventListener("visibilitychange", seen);
    return () => document.removeEventListener("visibilitychange", seen);
  }, [refresh]);
  useEffect(() => {
    if (!running || !watching) return;
    const every = setInterval(refresh, watchEvery);
    return () => clearInterval(every);
  }, [running, watching, refresh]);
  return { ...loaded, refresh };
}

function Branch({ changes }: { changes: Changes }) {
  return (
    <span className="flex min-w-0 items-center gap-1">
      <HugeiconsIcon icon={GitBranchIcon} strokeWidth={2} className="size-3.5 shrink-0" />
      <span className="truncate">{changes.branch || t("changes.detached")}</span>
      {changes.base && (
        <span className="shrink-0 text-muted-foreground tabular-nums">
          {t("changes.against", { base: changes.base })}
          {changes.ahead > 0 && ` ↑${changes.ahead}`}
          {changes.behind > 0 && ` ↓${changes.behind}`}
        </span>
      )}
    </span>
  );
}

function Scope({
  scope,
  onScope,
  branch,
}: {
  scope: ChangeScope;
  onScope: (scope: ChangeScope) => void;
  branch: boolean;
}) {
  return (
    <ToggleGroup
      size="sm"
      variant="outline"
      spacing={0}
      value={[String(scope)]}
      onValueChange={(value: string[]) => {
        const next = Number(value[0]);
        if (next) onScope(next);
      }}
    >
      <ToggleGroupItem value={String(ChangeScope.UNCOMMITTED)}>
        {t("changes.uncommitted")}
      </ToggleGroupItem>
      <ToggleGroupItem value={String(ChangeScope.BRANCH)} disabled={!branch}>
        {t("changes.branch")}
      </ToggleGroupItem>
    </ToggleGroup>
  );
}

function Message({ children, scope }: { children: React.ReactNode; scope: React.ReactNode }) {
  return (
    <div className="flex h-full flex-col">
      <Empty className="min-h-0">
        <EmptyHeader>
          <EmptyDescription>{children}</EmptyDescription>
        </EmptyHeader>
        {scope && <EmptyContent>{scope}</EmptyContent>}
      </Empty>
    </div>
  );
}

// changesPage is the panel's page of what changed.
function changesPage(
  session: string,
  loaded: Loaded,
  scope: ChangeScope,
  onScope: (scope: ChangeScope) => void,
): BrowserPage {
  const page = {
    id: `changes:${session}`,
    title: t("changes.title"),
    icon: <HugeiconsIcon icon={FileDiffIcon} strokeWidth={2} />,
  };
  const { changes, error } = loaded;
  if (!changes) {
    return {
      ...page,
      content: {
        type: "custom",
        element: error ? (
          <Message scope={null}>
            <PrivateErrorText>{error}</PrivateErrorText>
          </Message>
        ) : (
          <LinesSkeleton />
        ),
      },
    };
  }
  if (!changes.repository) {
    return {
      ...page,
      content: {
        type: "custom",
        element: <Message scope={null}>{t("changes.noRepository")}</Message>,
      },
    };
  }
  const toggle = <Scope scope={scope} onScope={onScope} branch={changes.base !== ""} />;
  if (changes.files.length === 0) {
    return {
      ...page,
      content: { type: "custom", element: <Message scope={toggle}>{t("changes.none")}</Message> },
    };
  }
  return {
    ...page,
    content: {
      type: "diff",
      diff: changes.diff,
      status: <Branch changes={changes} />,
      actions: toggle,
    },
  };
}

// useChangesPage is the side page of the session's changes, which follows
// them while it shows, and opens it; none where there is no side page.
export function useChangesPage(
  client: ChangesClient,
  session: Session,
): { page: BrowserPage; open: (() => void) | undefined } {
  const show = useShow();
  const update = useUpdatePage();
  const [scope, setScope] = useState(ChangeScope.UNCOMMITTED);
  const shown = useOpenPages().has(`changes:${session.id}`);
  const { changes, error } = useChanges(client, session, scope, shown);
  const locale = useMessageLocale();
  // biome-ignore lint/correctness/useExhaustiveDependencies: Page elements capture the selected catalog.
  const page = useMemo(
    () =>
      changesPage(
        session.id,
        { ...(changes && { changes }), ...(error && { error }) },
        scope,
        setScope,
      ),
    [session.id, changes, error, scope, locale],
  );
  useEffect(() => {
    if (shown) update?.(page);
  }, [shown, page, update]);
  return { page, open: show && (() => show(page)) };
}
