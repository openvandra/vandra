import { platform } from "nsh";
import type { EndpointPolicy } from "./endpoint.ts";

// Phones connect to a Node elsewhere and never run one of their own.
export function isPhone(): boolean {
  return platform.os === "ios" || platform.os === "android";
}

export function deviceOS(): EndpointPolicy {
  return platform.os === "ios" || platform.os === "android" ? platform.os : "macos";
}

// Android reports an unfolded device as a pad. Its main column can still be
// narrower than the model, permissions, context and send controls together.
export function compactControls(): boolean {
  return platform.idiom === "phone" || platform.os === "android";
}
