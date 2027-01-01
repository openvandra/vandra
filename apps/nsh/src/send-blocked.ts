import type { PreferencesState } from "./preferences-storage.ts";
import { sharedText, t } from "./views/messages.ts";

export type ComposerWork = "" | "sending" | "checking" | "attaching";

/** Why a new conversation cannot be sent now, shown beside its disabled composer; "" when it can. */
export function sendBlocked(state: {
  connected: boolean;
  disabled: boolean;
  work: ComposerWork;
  creation?: "pending" | "uncertain" | "accepted" | "rejected";
  ownBlocked: boolean;
  accountIssue?: "missing" | "signedOut";
  permissionIssue?: "unsupported" | "unavailable";
  preferencesStatus?: PreferencesState;
  preferencesError?: string;
  // waiting says what is still to be known of where it starts.
  waiting?: string;
}) {
  if (!state.connected) return "Not connected to the Node.";
  if (state.work === "checking") return "Checking whether the conversation was created…";
  if (state.work === "attaching") return "Adding files…";
  if (state.work === "sending" || state.creation === "pending") return "Sending…";
  if (state.creation === "uncertain")
    return "The last conversation may not have been created. Check its outcome first.";
  if (state.waiting) return state.waiting;
  if (state.preferencesStatus === "loading") return t("defaultPermission.loading");
  if (state.preferencesStatus === "saving") return t("defaultPermission.saving");
  if (state.preferencesStatus === "error") {
    const base = t("defaultPermission.loadFailed");
    return state.preferencesError ? `${base} (${state.preferencesError})` : base;
  }
  if (state.disabled) return "Waiting for this project's last change.";
  if (state.ownBlocked) return "Choose another model before sending.";
  if (state.accountIssue === "signedOut") return sharedText("draft.accountSignedOut");
  if (state.accountIssue === "missing") return sharedText("draft.accountRemoved");
  if (state.permissionIssue === "unsupported") return t("defaultPermission.unsupported");
  if (state.permissionIssue === "unavailable") return t("defaultPermission.unavailable");
  return "";
}
