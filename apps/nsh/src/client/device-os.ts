import { platform } from "nsh";
import type { EndpointPolicy } from "./endpoint.ts";

// Phones connect to a Node elsewhere and never run one of their own.
export function isPhone(): boolean {
  return platform.os === "ios" || platform.os === "android";
}

export function deviceOS(): EndpointPolicy {
  return platform.os === "ios" || platform.os === "android" ? platform.os : "macos";
}
