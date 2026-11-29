import type { Route } from "./route.ts";

// Area is the part of the app a page is in: the rail's item lit, and the
// sidebar beside it.
export type Area = "projects" | "providers" | "devices" | "sharing" | "usage" | "settings";

// areaOf is the area of route. The machines, how each is reached and the
// Network's relays are with the devices that use them, all under Network.
export function areaOf(route: Route): Area {
  switch (route.kind) {
    case "providers":
    case "sharing":
    case "usage":
    case "settings":
      return route.kind;
    case "devices":
    case "nodes":
    case "relays":
      return "devices";
    case "shared":
      return "sharing";
    default:
      return "projects";
  }
}
