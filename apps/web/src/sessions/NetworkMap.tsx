import { BrowserIcon, GlobeIcon, SmartPhone01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { cn } from "cn";
import { type ReactNode, useLayoutEffect, useMemo, useRef, useState } from "react";
import { StatusMark } from "@/components/status-mark";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { useMasking } from "../shared/Masked.tsx";
import { placeholder } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { dashes, RouteGlyph } from "./NetworkRoute.tsx";
import type { NetworkGraph } from "./network.ts";
import { isPhone } from "./network.ts";
import { type NetworkLayout, networkLayout, type PlacedNode, relayId } from "./networkLayout.ts";
import { urlHost } from "./relays.ts";

// A node as the diagram shows it: its icon, name and the line under it.
interface Shown {
  icon: ReactNode;
  name: string;
  sub?: string | undefined;
  online: boolean;
  here: boolean;
  tile: "round" | "pill" | "tall";
  relay?: boolean;
  // outside marks an Exit: lent across Networks, not one of this one's.
  outside?: boolean;
}

function hostOf(url: string) {
  try {
    return urlHost(url);
  } catch {
    return url;
  }
}

function shownNodes(graph: NetworkGraph, appName: (key: string) => string | undefined) {
  const shown = new Map<string, Shown>();
  for (const d of [...graph.devices, ...graph.temporary])
    shown.set(d.device.key, {
      icon: (
        <NodeIcon
          os={d.device.os}
          fallback={isPhone(d.device) ? SmartPhone01Icon : BrowserIcon}
          className="size-4"
        />
      ),
      name: d.device.name || d.device.key.slice(0, 12),
      sub: d.here ? t("network.here") : undefined,
      online: d.online,
      here: d.here,
      tile: "tall",
    });
  for (const r of graph.relays)
    shown.set(relayId(r.url), {
      icon: <HugeiconsIcon icon={GlobeIcon} strokeWidth={2} className="size-4" />,
      name: hostOf(r.url),
      online: r.registered.length > 0,
      here: false,
      tile: "pill",
      relay: true,
    });
  for (const m of graph.machines)
    shown.set(m.key, {
      icon: <NodeIcon os={m.os} className="size-4" />,
      name: m.name,
      sub: m.here ? t("network.here") : appName(m.key),
      online: m.online,
      here: m.here,
      tile: "round",
    });
  for (const e of graph.exits)
    shown.set(e.id, {
      icon: <NodeIcon className="size-4" />,
      name: e.name,
      sub: t("network.borrowed"),
      online: e.online,
      here: false,
      tile: "round",
      outside: true,
    });
  for (const l of graph.lent)
    shown.set(l.id, {
      icon: <NodeIcon className="size-4" />,
      name: l.name,
      sub: t("network.lent"),
      online: false,
      here: false,
      tile: "round",
      outside: true,
    });
  return shown;
}

function useWidth() {
  const ref = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    const element = ref.current;
    if (!element) return;
    const observer = new ResizeObserver(([entry]) => setWidth(entry!.contentRect.width));
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return [ref, width] as const;
}

// NetworkMap draws the Network as its Nodes say it is connected: a node
// for each phone or browser, relay and machine, an edge for each path in
// use. A node opens its details.
export function NetworkMap({
  graph,
  appName,
  details,
}: {
  graph: NetworkGraph;
  // appName names a machine's desktop app, if it has one.
  appName: (key: string) => string | undefined;
  details: (id: string) => ReactNode;
}) {
  const [ref, width] = useWidth();
  const [open, setOpen] = useState<string>();
  const [pointed, setPointed] = useState<string>();
  const layout = useMemo(() => (width ? networkLayout(graph, width) : undefined), [graph, width]);
  const shown = useMemo(() => shownNodes(graph, appName), [graph, appName]);
  const lit = pointed ?? open;
  return (
    <figure className="flex flex-col gap-3" aria-label={t("network.map")}>
      <div ref={ref} className="relative w-full" style={{ height: layout?.height }}>
        {layout && <Edges layout={layout} lit={lit} width={width} />}
        {layout && <Heads width={width} />}
        {layout?.nodes.map((node) => {
          const s = shown.get(node.id);
          if (!s) return null;
          return (
            <MapNode
              key={node.id}
              node={node}
              shown={s}
              width={width}
              open={open === node.id}
              dim={!!lit && lit !== node.id && !linked(layout, lit, node.id)}
              onOpen={(next) => setOpen(next ? node.id : undefined)}
              onPoint={(on) => setPointed(on ? node.id : undefined)}
            >
              {open === node.id && details(node.id)}
            </MapNode>
          );
        })}
      </div>
      <figcaption className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground">
        {(["direct", "through", "registered"] as const).map((style) => (
          <span key={style} className="inline-flex items-center gap-2">
            <RouteGlyph style={style} />
            {t(legend[style])}
          </span>
        ))}
      </figcaption>
    </figure>
  );
}

const legend = {
  direct: "network.legendDirect",
  through: "network.legendThrough",
  registered: "network.legendRegistered",
} as const;

const linked = (layout: NetworkLayout, a: string, b: string) =>
  layout.edges.some((e) => e.ends.includes(a) && e.ends.includes(b));

function Heads({ width }: { width: number }) {
  return (
    <div className="pointer-events-none absolute inset-x-0 top-0 text-xs text-muted-foreground">
      {(["network.devices", "network.relays", "network.machines"] as const).map((key, i) => (
        <span
          key={key}
          className="absolute -translate-x-1/2 truncate text-center"
          style={{ left: (width * (1 + 2 * i)) / 6, width: width / 3 }}
        >
          {t(key)}
        </span>
      ))}
    </div>
  );
}

function Edges({
  layout,
  lit,
  width,
}: {
  layout: NetworkLayout;
  lit?: string | undefined;
  width: number;
}) {
  return (
    <svg
      aria-hidden
      className="pointer-events-none absolute inset-0 overflow-visible"
      viewBox={`0 0 ${width} ${layout.height}`}
    >
      {layout.edges.map((edge) => {
        const on = !lit || edge.ends.includes(lit);
        return (
          <path
            key={edge.id}
            d={edge.d}
            fill="none"
            strokeWidth={1.5}
            strokeLinecap="round"
            strokeDasharray={dashes[edge.style]}
            className={cn(
              "motion-fade transition-opacity",
              edge.style === "registered" ? "stroke-muted-foreground" : "stroke-foreground",
              on ? (edge.style === "registered" ? "opacity-60" : "opacity-80") : "opacity-10",
            )}
          />
        );
      })}
    </svg>
  );
}

const tiles = {
  round: "size-10 rounded-full",
  pill: "h-8 w-12 rounded-full",
  tall: "h-10 w-8 rounded-md",
};
// Half each tile's height: its centre is where its edges meet.
const tileMiddle = { round: 20, pill: 16, tall: 20 };

function MapNode({
  node,
  shown,
  width,
  open,
  dim,
  onOpen,
  onPoint,
  children,
}: {
  node: PlacedNode;
  shown: Shown;
  width: number;
  open: boolean;
  dim: boolean;
  onOpen: (open: boolean) => void;
  onPoint: (on: boolean) => void;
  children: ReactNode;
}) {
  const masked = useMasking() && !shown.relay;
  return (
    <Popover open={open} onOpenChange={onOpen}>
      <PopoverTrigger
        render={
          <button
            type="button"
            aria-label={masked ? undefined : shown.name}
            className={cn(
              "group absolute flex -translate-x-1/2 flex-col items-center gap-1 rounded-md outline-none motion-fade transition-opacity focus-visible:ring-2 focus-visible:ring-ring",
              dim && "opacity-30",
            )}
            style={{ left: node.x, top: node.y - tileMiddle[shown.tile], width: width / 3 }}
            onPointerEnter={() => onPoint(true)}
            onPointerLeave={() => onPoint(false)}
          />
        }
      >
        <span
          className={cn(
            "relative flex items-center justify-center border motion-hover transition-colors",
            tiles[shown.tile],
            shown.here
              ? "border-primary bg-primary text-primary-foreground"
              : "border-border bg-card group-hover:border-foreground",
            shown.outside && "border-dashed",
            !shown.online && !shown.here && "text-muted-foreground",
          )}
        >
          {shown.icon}
          {shown.online && (
            <StatusMark
              tone="success"
              label={t("devices.online")}
              className="absolute -end-0.5 -top-0.5 rounded-full ring-2 ring-background"
            />
          )}
        </span>
        <span
          className={cn(
            "max-w-full truncate rounded-sm bg-background px-1 text-center text-xs",
            shown.here && "font-medium",
            !shown.online && "text-muted-foreground",
          )}
        >
          {masked ? placeholder : shown.name}
        </span>
        {shown.sub && (
          <span className="-mt-1 max-w-full truncate rounded-sm bg-background px-1 text-center text-xs text-muted-foreground">
            {shown.sub}
          </span>
        )}
      </PopoverTrigger>
      <PopoverContent sheetTitle={masked ? "***" : shown.name}>{children}</PopoverContent>
    </Popover>
  );
}
