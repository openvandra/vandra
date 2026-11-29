import { t } from "../shared/messages.ts";
import { type Route, routeHref } from "./route.ts";

// devicesBack is the way back from a page under the Network: to the
// machine, named, whose setting it is, or to the Network page.
export const devicesBack = (back: Route, label?: string) => ({
  href: routeHref(back),
  label: label ?? t("network.title"),
});

// networkBack is the way back to the Network page.
export const networkBack = devicesBack({ kind: "devices" });
