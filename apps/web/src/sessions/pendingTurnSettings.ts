import { type Session, SessionState, type Turn } from "@vandra/app";

export interface PermissionApplyFailure {
  error: string;
  activeLevel: string;
}

export interface ComposerNoticeParts {
  permissionError?: string | undefined;
  applyError?: string | undefined;
  modelError?: string | undefined;
  forkError?: string | undefined;
  compactError?: string | undefined;
  otherNotice?: string | undefined;
}

// permissionApplyError returns the agent's permission apply failure when it
// matches the session's current permission revision.
export function permissionApplyError(
  session: Pick<Session, "applied" | "permissionRevision">,
): string {
  return session.applied?.error && session.applied.revision === session.permissionRevision
    ? session.applied.error
    : "";
}

// permissionApplyFailure returns the agent's permission apply failure for the
// current revision together with the still-effective permission level when it
// differs from the requested level.
export function permissionApplyFailure(
  session: Pick<Session, "applied" | "permission" | "permissionRevision">,
): PermissionApplyFailure | undefined {
  const error = permissionApplyError(session);
  if (!error) return undefined;
  const active = session.applied?.level ?? "";
  return {
    error,
    activeLevel: active && active !== session.permission ? active : "",
  };
}

// joinNotices keeps permission rejections, agent permission apply failures,
// and other command errors visible side by side so an older model/command
// error never hides a permission conflict or downgrade failure.
export function joinNotices(parts: ComposerNoticeParts): string {
  return [
    parts.permissionError,
    parts.applyError,
    parts.modelError,
    parts.forkError,
    parts.compactError,
    parts.otherNotice,
  ]
    .filter((s): s is string => !!s)
    .join(" · ");
}

// guestPermissionApplyFailed reports whether the current permission revision
// failed to apply without exposing any raw plugin diagnostic string to guests.
export function guestPermissionApplyFailed(
  session: Pick<Session, "applied" | "permissionRevision">,
): boolean {
  return permissionApplyError(session) !== "";
}

// pendingPermissionNotice returns the active vs chosen permission levels when
// a running turn stays on an earlier level and the new level takes effect next
// turn (excluding failed mid-turn changes, which report permissionApplyError).
export function pendingPermissionNotice(
  session: Pick<Session, "state" | "elsewhere" | "permission" | "permissionRevision" | "applied">,
): { running: string; chosen: string } | undefined {
  if (session.state !== SessionState.RUNNING || session.elsewhere) return undefined;
  const running = session.applied?.level;
  if (!running || running === session.permission) return undefined;
  if (permissionApplyError(session)) return undefined;
  return { running, chosen: session.permission };
}

// hasPendingModelOrEffort says whether a running turn started with a different
// model or effort than the session's current choice, backed by the Node's Turn
// record so reloads and other clients agree.
export function hasPendingModelOrEffort(
  session: Pick<Session, "state" | "elsewhere" | "model" | "effort">,
  runningTurn: Pick<Turn, "model" | "effort" | "via"> | undefined,
): boolean {
  if (session.state !== SessionState.RUNNING || session.elsewhere || !runningTurn) return false;
  if (runningTurn.model !== undefined && runningTurn.model !== session.model) {
    return true;
  }
  if (runningTurn.effort !== undefined && runningTurn.effort !== session.effort) {
    return true;
  }
  if (
    runningTurn.model === undefined &&
    runningTurn.via?.model &&
    session.model &&
    runningTurn.via.model !== session.model
  ) {
    return true;
  }
  return false;
}
