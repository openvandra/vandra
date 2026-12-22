import {
  DndContext,
  type DragEndEvent,
  type DragOverEvent,
  DragOverlay,
  type DragStartEvent,
  MouseSensor,
  pointerWithin,
  TouchSensor,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import { cn } from "cn";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { chipVariants } from "@/components/chip";
import { Tabs, TabsList } from "@/components/ui/tabs";
import { useMasking } from "../shared/Masked.tsx";
import { OtherAgentDialog } from "./OtherAgentDialog.tsx";
import { NowRule, QuotaAxes } from "./QuotaAxes.tsx";
import { type ChipPlace, QuotaChip } from "./QuotaChip.tsx";
import { QuotaSourceRow } from "./QuotaSourceRow.tsx";
import { QuotaTabTrigger, tabOf } from "./QuotaTabTrigger.tsx";
import { QuotaTray, TRAY } from "./QuotaTray.tsx";
import {
  confirms,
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
// dragged, or staged and moved here. Held over another agent's tab, a
// dragged session opens it; a move to another agent's source is confirmed.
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
  const [pending, setPending] = useState<{ keys: string[]; to: string }>();
  const [overTab, setOverTab] = useState<string>();
  // A finger drags once held still, so that it still scrolls the page.
  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 4 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 250, tolerance: 8 } }),
  );
  // When a drag last ended: the click that ends it opens nothing. dnd-kit
  // stops that click before React sees it, but not the link it would follow.
  const ended = useRef(0);
  useEffect(() => {
    const click = (event: MouseEvent) => {
      if (Date.now() - ended.current < 500) event.preventDefault();
    };
    addEventListener("click", click, true);
    return () => removeEventListener("click", click, true);
  }, []);
  useEffect(() => {
    if (overTab === undefined) return;
    const timer = setTimeout(() => setChosen(overTab), 400);
    return () => clearTimeout(timer);
  }, [overTab]);

  const masked = useMasking();
  const sources = tabs.flatMap((t) => t.sources);
  const where = new Map<string, { session: QuotaSession; from: QuotaSource }>();
  for (const from of sources)
    for (const session of from.sessions) where.set(session.key, { session, from });
  // plan is how key moves to to; request asks to confirm another agent's.
  const plan = (key: string, to: QuotaSource) => {
    const at = where.get(key);
    return at ? move(at.session, at.from, to, nodes, confirms(at.from, to)) : undefined;
  };
  const movable = (key: string) => {
    if (masked) return false;
    const at = where.get(key);
    return at !== undefined && targets(at.session, at.from, tabs, nodes).length > 0;
  };
  const stillStaged = staged.filter((key) => where.has(key));
  const stage = (key: string, on: boolean) =>
    setStaged((keys) =>
      on ? [...keys.filter((k) => k !== key), key] : keys.filter((k) => k !== key),
    );

  const go = async (key: string, to: QuotaSource) => {
    const at = where.get(key);
    const p = plan(key, to);
    if (!at || !p?.ok) return;
    if (!(await onMove(at.session, to, p))) return;
    stage(key, false);
    if (at.session.running) setWaiting((w) => new Set(w).add(key));
  };
  // request moves keys to to: those of its agent at once, the others
  // once confirmed.
  const request = (keys: string[], to: QuotaSource) => {
    const other = keys.filter((key) => {
      const at = where.get(key);
      return at !== undefined && confirms(at.from, to);
    });
    for (const key of keys) if (!other.includes(key)) void go(key, to);
    if (other.length > 0) setPending({ keys: other, to: to.id });
  };

  const chip = (session: QuotaSession, place: ChipPlace) => {
    return (
      <QuotaChip
        key={`${place}:${session.key}`}
        session={session}
        place={place}
        href={href(session)}
        movable={movable(session.key)}
        staged={stillStaged.includes(session.key)}
        waiting={session.running && waiting.has(session.key)}
        onUnstage={() => stage(session.key, false)}
      />
    );
  };

  const keyOf = (id: unknown) => String(id).slice(String(id).indexOf(":") + 1);
  const onDragStart = (event: DragStartEvent) => setDragging(keyOf(event.active.id));
  const onDragOver = (event: DragOverEvent) => {
    setOverTab(tabOf(event.over?.id));
  };
  const onDragDone = () => {
    setDragging(undefined);
    setOverTab(undefined);
    ended.current = Date.now();
  };
  const onDragEnd = (event: DragEndEvent) => {
    onDragDone();
    const key = keyOf(event.active.id);
    const over = event.over?.id;
    if (over === TRAY) return stage(key, true);
    const to = sources.find((s) => s.id === over);
    if (to && plan(key, to)?.ok) request([key], to);
  };

  const weeks = weekAxis(now);
  const hours = hourAxis(now);
  const pendingTo = sources.find((s) => s.id === pending?.to);
  const pendingSessions = (pending?.keys ?? []).flatMap((key) => {
    const at = where.get(key);
    return at ? [at.session] : [];
  });
  return (
    <DndContext
      sensors={sensors}
      collisionDetection={pointerWithin}
      onDragStart={onDragStart}
      onDragOver={onDragOver}
      onDragEnd={onDragEnd}
      onDragCancel={onDragDone}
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
                      <QuotaTabTrigger
                        key={t.agent}
                        agent={t.agent}
                        accepts={
                          dragging !== undefined &&
                          t.agent !== tab.agent &&
                          t.sources.some((s) => plan(dragging, s)?.ok)
                        }
                      >
                        {t.name}
                      </QuotaTabTrigger>
                    ))}
                  </TabsList>
                </Tabs>
              </div>
            )}
            <div>
              <QuotaAxes />
              <div className="relative isolate">
                <NowRule />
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
                        !masked && movers.length > 0 ? () => request(movers, source) : undefined
                      }
                      chips={
                        source.sessions.length > 0 && source.sessions.map((s) => chip(s, "source"))
                      }
                    />
                  );
                })}
              </div>
            </div>
          </div>
        )}
      </AgentAppPage>
      <DragOverlay dropAnimation={null}>
        {dragging && where.get(dragging) && (
          <span className={cn(chipVariants({ variant: "muted", size: "md" }), "shadow-raised")}>
            <span className="truncate">
              {masked
                ? "***"
                : where.get(dragging)!.session.title || where.get(dragging)!.session.id}
            </span>
          </span>
        )}
      </DragOverlay>
      <OtherAgentDialog
        sessions={pendingSessions}
        to={pendingSessions.length > 0 ? pendingTo : undefined}
        agent={tabs.find((t) => t.agent === pendingTo?.agent)?.name ?? ""}
        onClose={() => setPending(undefined)}
        onConfirm={() => {
          if (pending && pendingTo) for (const key of pending.keys) void go(key, pendingTo);
          setPending(undefined);
        }}
      />
    </DndContext>
  );
}
