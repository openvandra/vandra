import { type Share, ShareLevel, ShareState } from "@vandra/app";
import { t } from "../shared/messages.ts";
import { clock } from "./turns.ts";
export const shareLevels = [
  ShareLevel.VIEW,
  ShareLevel.MESSAGE,
  ShareLevel.APPROVE,
  ShareLevel.MANAGE,
] as const;
export { guestLevel as levelLabel } from "./GuestLabels.tsx";
export const scopeLabel = (scope: Share["scope"]) =>
  t(
    scope?.kind.case === "from"
      ? "guest.from"
      : scope?.kind.case === "snapshot"
        ? "share.snapshot"
        : "guest.whole",
  );
export const stateLabel = (state: ShareState) =>
  t(
    state === ShareState.ACTIVE
      ? "share.active"
      : state === ShareState.REVOKED
        ? "share.revoked"
        : state === ShareState.EXPIRED
          ? "share.expired"
          : "share.pending",
  );
export const expiryLabel = (ms: bigint) => (ms ? clock(Number(ms)) : t("share.never"));
