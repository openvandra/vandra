import {
  DndContext,
  type DragEndEvent,
  DragOverlay,
  type DragStartEvent,
  MouseSensor,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import { cn } from "cn";
import { type ReactNode, useState } from "react";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { chipVariants } from "@/components/chip";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { OtherAgentDialog } from "./OtherAgentDialog.tsx";
import { QuotaAxes } from "./QuotaAxes.tsx";
import { type ChipPlace, QuotaChip } from "./QuotaChip.tsx";
import { QuotaSourceRow } from "./QuotaSourceRow.tsx";
import { QuotaTray, TRAY } from "./QuotaTray.tsx";
import {
  type Move,
  move,
  type QuotaNode,
  type QuotaSession,
  type QuotaSource,
  type QuotaTab,
  targets,
} from "./quotaSources.ts";
import { hourAxis, weekAxis } from "./quotaTimeline.ts";

export type MoveTo = (
  session: QuotaSession,
  to: QuotaSource,
  plan: Extract<Move, { ok: true }>,
) => Promise<boolean>;

// QuotaBoard is the Network's quotas by agent, each source on the same
// two axes, and the sessions on each, which are moved by hand alone:
// dragged, or staged and moved here.
export function QuotaBoard({
  title,
  empty,
  tabs,
  nodes,
  now,
  href,
  onMove,
}: {
  title: string;
  // empty is shown while there is no source.
  empty: ReactNode;
  tabs: QuotaTab[];
  nodes: QuotaNode[];
  now: number;
  href: (session: QuotaSession) => string;
  onMove: MoveTo;
}) {
  const [chosen, setChosen] = useState<string>();
  const tab = tabs.find((t) => t.agent === chosen) ?? tabs[0];
  const [staged, setStaged] = useState<string[]>([]);
  const [waiting, setWaiting] = useState<ReadonlySet<string>>(new Set());
  const [dragging, setDragging] = useState<string>();
  const [other, setOther] = useState<string>();
  const sensors = useSensors(useSensor(MouseSensor, { activationConstraint: { distance: 4 } }));

  const sources = tabs.flatMap((t) => t.sources);
  const where = new Map<string, { session: QuotaSession; from: QuotaSource }>();
  for (const from of sources)
    for (const session of from.sessions) where.set(session.key, { session, from });
  const plan = (key: string, to: QuotaSource, confirmed = false) => {
    const at = where.get(key);
    return at ? move(at.session, at.from, to, nodes, confirmed) : undefined;
  };
  const movable = (key: string) => {
    const at = where.get(key);
    return at !== undefined && targets(at.session, at.from, tabs, nodes).length > 0;
  };
  const stillStaged = staged.filter((key) => where.has(key));
  const stage = (key: string, on: boolean) =>
    setStaged((keys) =>
      on ? [...keys.filter((k) => k !== key), key] : keys.filter((k) => k !== key),
    );

  const go = async (key: string, to: QuotaSource, confirmed = false) => {
    const at = where.get(key);
    const p = plan(key, to, confirmed);
    if (!at || !p?.ok) return;
    if (!(await onMove(at.session, to, p))) return;
    stage(key, false);
    if (at.session.running) setWaiting((w) => new Set(w).add(key));
  };

  const chip = (session: QuotaSession, place: ChipPlace) => {
    const at = where.get(session.key);
    return (
      <QuotaChip
        key={`${place}:${session.key}`}
        session={session}
        place={place}
        href={href(session)}
        movable={movable(session.key)}
        staged={stillStaged.includes(session.key)}
        waiting={session.running && waiting.has(session.key)}
        otherAgent={at !== undefined && targets(at.session, at.from, tabs, nodes, true).length > 0}
        onStage={(on) => stage(session.key, on)}
        onOtherAgent={() => setOther(session.key)}
      />
    );
  };

  const keyOf = (id: unknown) => String(id).slice(String(id).indexOf(":") + 1);
  const onDragStart = (event: DragStartEvent) => setDragging(keyOf(event.active.id));
  const onDragEnd = (event: DragEndEvent) => {
    setDragging(undefined);
    const key = keyOf(event.active.id);
    const over = event.over?.id;
    if (over === TRAY) return stage(key, true);
    const to = sources.find((s) => s.id === over);
    if (to) void go(key, to);
  };

  const weeks = weekAxis(now);
  const hours = hourAxis(now);
  const forOther = other === undefined ? undefined : where.get(other);
  return (
    <DndContext
      sensors={sensors}
      onDragStart={onDragStart}
      onDragEnd={onDragEnd}
      onDragCancel={() => setDragging(undefined)}
    >
      <AgentAppPage
        title={title}
        footer={
          tab && (
            <QuotaTray
              accepts={dragging !== undefined && !stillStaged.includes(dragging)}
              chips={
                stillStaged.length > 0 &&
                stillStaged.map((key) => chip(where.get(key)!.session, "tray"))
              }
            />
          )
        }
      >
        {!tab ? (
          empty
        ) : (
          <div className="flex flex-col gap-4">
            {tabs.length > 1 && (
              // The first tab's word on the page's start line, as a
              // page's own tabs are.
              <div className="[&_[data-slot=tabs-list]]:ps-0 [&_[data-slot=tabs-trigger]:first-child]:border-s-0 [&_[data-slot=tabs-trigger]:first-child]:ps-0">
                <Tabs value={tab.agent} onValueChange={(v) => setChosen(String(v))}>
                  <TabsList variant="line" rule>
                    {tabs.map((t) => (
                      <TabsTrigger key={t.agent} value={t.agent}>
                        {t.name}
                      </TabsTrigger>
                    ))}
                  </TabsList>
                </Tabs>
              </div>
            )}
            <div>
              <QuotaAxes weeks={weeks} hours={hours} />
              {tab.sources.map((source) => {
                const movers = stillStaged.filter((key) => plan(key, source)?.ok);
                return (
                  <QuotaSourceRow
                    key={source.id}
                    source={source}
                    weeks={weeks}
                    hours={hours}
                    now={now}
                    accepts={dragging !== undefined && plan(dragging, source)?.ok === true}
                    onMoveHere={
                      movers.length > 0
                        ? () => {
                            for (const key of movers) void go(key, source);
                          }
                        : undefined
                    }
                    chips={
                      source.sessions.length > 0 && source.sessions.map((s) => chip(s, "source"))
                    }
                  />
                );
              })}
            </div>
          </div>
        )}
      </AgentAppPage>
      <DragOverlay dropAnimation={null}>
        {dragging && where.get(dragging) && (
          <span className={cn(chipVariants({ variant: "muted", size: "md" }), "shadow-raised")}>
            <span className="truncate">
              {where.get(dragging)!.session.title || where.get(dragging)!.session.id}
            </span>
          </span>
        )}
      </DragOverlay>
      <OtherAgentDialog
        session={forOther?.session}
        sources={forOther ? targets(forOther.session, forOther.from, tabs, nodes, true) : []}
        tabs={tabs}
        onClose={() => setOther(undefined)}
        onConfirm={(to) => {
          if (other) void go(other, to, true);
          setOther(undefined);
        }}
      />
    </DndContext>
  );
}
