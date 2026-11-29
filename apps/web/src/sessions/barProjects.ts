import type { Route } from "./route.ts";

// projectPage is the page the bar's projects button goes to from route:
// a new conversation's project's page; from settings, usage or devices,
// the machine's page. Null where the list is the button's own, to show
// and hide there: on a project's page, the machine's, and a
// conversation's, where it opens over the conversation. node is the
// machine's, if not this one's.
export function projectPage(route: Route, node: { node?: string }): Route | null {
  switch (route.kind) {
    case "project":
    case "conversation":
      return null;
    case "home":
    case "new":
      if (route.kind === "home" || !route.project) return null;
      return { kind: "project", path: route.project, ...node };
    default:
      return { kind: "new", ...node };
  }
}

// Where the projects' list stands: on a phone, a sheet beside the bar;
// wider, docked beside the page. here: the list is the button's own on
// this page.
export type ProjectsList = { phone: boolean; here: boolean; sheet: boolean; docked: boolean };

// projectsShown is whether the bar's projects button is lit: its list is
// showing on its page, and a tap on it hides it.
export function projectsShown({ phone, here, sheet, docked }: ProjectsList): boolean {
  return phone ? sheet : here && docked;
}

// projectsTap is what a tap on the bar's projects button does: hides the
// list if it shows; else, where the list is its own, shows it, and
// elsewhere goes to its page, the list as it was.
export function projectsTap(list: ProjectsList): "hide" | "show" | "go" {
  if (projectsShown(list)) return "hide";
  return list.here ? "show" : "go";
}
