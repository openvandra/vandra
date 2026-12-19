import { Fragment } from "react";
import { Masked } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { type Route, type RouteLabel, routeKey } from "./network.ts";
import type { EdgeStyle } from "./networkLayout.ts";
import { urlHost } from "./relays.ts";

// dashes are each edge style's stroke, in the diagram and its legend.
export const dashes: Record<EdgeStyle, string | undefined> = {
  direct: undefined,
  through: "1.5 4",
  registered: "1.5 4",
};

// RouteGlyph is a short stretch of an edge, as the diagram draws it.
export function RouteGlyph({ style }: { style: EdgeStyle }) {
  return (
    <svg
      aria-hidden
      viewBox="0 0 24 8"
      // grid: mark (a stretch of line, sized as a glyph)
      className="h-2 w-6 shrink-0 overflow-visible"
    >
      <line
        x1="1"
        y1="4"
        x2="23"
        y2="4"
        strokeWidth={1.5}
        strokeLinecap="round"
        strokeDasharray={dashes[style]}
        className={style === "registered" ? "stroke-muted-foreground" : "stroke-foreground"}
      />
    </svg>
  );
}

const styleOf = (r: Route): EdgeStyle => (r.kind === "direct" ? "direct" : "through");

// through names what a route goes through: its relay's host or its
// machine; nothing for a direct one.
function through(r: Route, machine: (key: string) => string): string {
  if (r.kind === "direct") return "";
  if (r.kind === "forwarded") return machine(r.through);
  try {
    return urlHost(r.relay);
  } catch {
    return r.relay;
  }
}

const routeName = (r: Route, machine: (key: string) => string) =>
  r.kind === "direct" ? t("network.direct") : t("network.via", { name: through(r, machine) });

function routeText(
  label: Exclude<RouteLabel, { kind: "mixed" }>,
  machine: (key: string) => string,
): string {
  switch (label.kind) {
    case "here":
      return t("network.here");
    case "none":
      return t("network.noRoute");
    case "relay":
      return t("network.registered", { n: label.machines });
    case "route": {
      const n = label.count;
      if (label.count < 2) return routeName(label.route, machine);
      return label.route.kind === "direct"
        ? t("network.directCount", { n })
        : t("network.viaCount", { name: through(label.route, machine), n });
    }
  }
}

export function RouteName({
  label,
  machine,
}: {
  label: RouteLabel;
  machine: (key: string) => string;
}) {
  if (label.kind === "mixed") {
    return label.routes.map((route, index) => (
      <Fragment key={routeKey(route)}>
        {index > 0 && ", "}
        <RouteName label={{ kind: "route", route, count: 1 }} machine={machine} />
      </Fragment>
    ));
  }
  if (label.kind !== "route" || label.route.kind === "direct") return routeText(label, machine);
  const replacement =
    label.count < 2
      ? t("network.via", { name: "***" })
      : t("network.viaCount", { name: "***", n: label.count });
  return <Masked value={routeText(label, machine)} replacement={replacement} />;
}

// RouteText says how something connects, after the glyph of its edge.
export function RouteText({
  label,
  machine,
}: {
  label: RouteLabel;
  machine: (key: string) => string;
}) {
  const style =
    label.kind === "route"
      ? styleOf(label.route)
      : label.kind === "mixed"
        ? styleOf(label.routes[0]!)
        : label.kind === "relay" && label.machines > 0
          ? "registered"
          : undefined;
  return (
    <span className="inline-flex min-w-0 items-center gap-2">
      {style && <RouteGlyph style={style} />}
      <span className="truncate">
        <RouteName label={label} machine={machine} />
      </span>
    </span>
  );
}
