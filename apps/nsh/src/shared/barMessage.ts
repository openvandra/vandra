// What the iOS app's vertical bar shows and what is tapped on it: see
// shellBar.ts.

/** BarEdge is the side of the screen the bar is on. */
export type BarEdge = "leading" | "trailing";

/** BarArea is a button of the bar that goes to an area of the app. */
type BarArea = "projects" | "settings" | "usage" | "devices";

/** A line of the bar's menu: an action, or one of a group to choose from. */
export interface BarMenuItem {
  id: string;
  label: string;
  /** Lines of one group are a choice, the checked one chosen. */
  group?: string;
  checked?: boolean;
}

/** BarState is what the bar's buttons show. */
export interface BarState {
  /** The area the page is in. */
  area: BarArea | "providers" | "sharing";
  /** The projects' list shows: the projects button is lit. */
  projects: boolean;
  /** The side panel's button: none where the page has no panel. */
  panel: "none" | "closed" | "open";
  /**
   * The agent's pages waiting in the closed panel, a count on its button
   * where the page shows no small window for them.
   */
  pages?: { count: number; attention: boolean };
  back: boolean;
  forward: boolean;
  /** An update waits: the menu's button has the status dot. */
  update: boolean;
  /** The page's theme is dark, for the bar's glass. */
  dark: boolean;
  menu: BarMenuItem[];
}

/** BarAction is a tap on the bar. */
export type BarAction =
  | { do: "area"; area: BarArea }
  | { do: "panel" | "back" | "forward" }
  | { do: "menu"; item: string };

/** What the app says of the bar. */
export type BarMessage = { edge: BarEdge | null } | { action: BarAction };

const areas: readonly string[] = ["projects", "settings", "usage", "devices"];

/** parseBarMessage reads a message from the app; null if it is not the bar's. */
export function parseBarMessage(data: string): BarMessage | null {
  let body: unknown;
  try {
    body = JSON.parse(data);
  } catch {
    return null;
  }
  if (typeof body !== "object" || body === null) return null;
  const m = body as Record<string, unknown>;
  if (m.kind === "verticalBar") {
    if (m.edge === "leading" || m.edge === "trailing") return { edge: m.edge };
    return m.edge === "none" ? { edge: null } : null;
  }
  if (m.kind !== "bar") return null;
  switch (m.do) {
    case "area":
      return typeof m.area === "string" && areas.includes(m.area)
        ? { action: { do: "area", area: m.area as BarArea } }
        : null;
    case "panel":
    case "back":
    case "forward":
      return { action: { do: m.do } };
    case "menu":
      return typeof m.item === "string" ? { action: { do: "menu", item: m.item } } : null;
    default:
      return null;
  }
}

const schemes = ["system", "light", "dark"] as const;

/**
 * barMenu is the bar's menu, its lines' words aside: the areas that have
 * no button of their own, the theme to choose, whether Enter sends, and
 * the updates while one waits.
 */
export function barMenu({
  scheme,
  sends,
  update,
}: {
  scheme: (typeof schemes)[number];
  sends: boolean;
  update: boolean;
}): Omit<BarMenuItem, "label">[] {
  return [
    { id: "providers" },
    { id: "sharing" },
    ...schemes.map((s) => ({ id: `scheme.${s}`, group: "scheme", checked: s === scheme })),
    { id: "enterSends", checked: sends },
    ...(update ? [{ id: "update" }] : []),
  ];
}
