import type { Remote } from "@openvandra/keywire/state";
import type { Session } from "@vandra/app";
import { useMemo, useState } from "react";
import { Button } from "@/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { t } from "../shared/messages.ts";
import { flowRuns } from "./flowRuns.ts";
import { sessionTitle } from "./projects.ts";
import { useSessionQueue } from "./useSessionQueue.ts";

// Subscribe only to the queues on the expanded page.
const pageSize = 4;

type Props = {
  client: Remote;
  sessions: readonly Session[];
  disabled: boolean;
  openRun: (id: string) => void;
};

export function FlowRunList({ client, sessions, disabled, openRun }: Props) {
  const runs = useMemo(() => flowRuns(sessions), [sessions]);
  const [page, setPage] = useState(0);
  const [open, setOpen] = useState(false);
  if (!runs.length) return null;
  const pages = Math.ceil(runs.length / pageSize);
  const current = Math.min(page, pages - 1);
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <CollapsibleTrigger render={<Button variant="outline" size="sm" disabled={disabled} />}>
        {t("flow.runs", { n: runs.length })}
      </CollapsibleTrigger>
      <CollapsibleContent className="flex flex-col gap-1 pt-2">
        {open &&
          runs
            .slice(current * pageSize, (current + 1) * pageSize)
            .map((session) => (
              <FlowRunRow
                key={session.id}
                client={client}
                session={session}
                openRun={openRun}
                disabled={disabled}
              />
            ))}
        {pages > 1 && (
          <div className="flex items-center justify-between gap-2">
            <Button
              variant="ghost"
              size="sm"
              disabled={disabled || current === 0}
              onClick={() => setPage(current - 1)}
            >
              {t("sharing.previous")}
            </Button>
            <span className="text-xs text-muted-foreground">
              {current + 1} / {pages}
            </span>
            <Button
              variant="ghost"
              size="sm"
              disabled={disabled || current + 1 >= pages}
              onClick={() => setPage(current + 1)}
            >
              {t("sharing.next")}
            </Button>
          </div>
        )}
      </CollapsibleContent>
    </Collapsible>
  );
}

function FlowRunRow({
  client,
  session,
  openRun,
  disabled,
}: Omit<Props, "sessions"> & { session: Session }) {
  const { flow } = useSessionQueue(client, session.id);
  return (
    <Button
      variant="ghost"
      size="sm"
      disabled={disabled}
      className="w-full justify-between gap-2"
      onClick={() => openRun(session.id)}
    >
      <span className="truncate">{sessionTitle(session)}</span>
      {flow.length > 0 && (
        <span className="shrink-0 text-xs text-muted-foreground">
          {t("flow.started", { n: flow.filter((step) => step.turn).length, total: flow.length })}
        </span>
      )}
    </Button>
  );
}
