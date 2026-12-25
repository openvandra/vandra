import { Failure } from "@openvandra/keywire/state";
import { type Update, type UpdateFailure, UpdateFailureReason, UpdateState } from "@vandra/app";
import type { StatusTone } from "@/components/status-mark";
import { type MessageKey, t } from "../shared/messages.ts";

// updateOffered says whether the Node has a release it can install now.
export function updateOffered(update: Update | undefined): boolean {
  return (
    !!update?.available &&
    !update.unsupported &&
    update.state !== UpdateState.DOWNLOADING &&
    update.state !== UpdateState.READY &&
    update.state !== UpdateState.CHECKING
  );
}

// updateRefused says the Node installs the release it offers only when a
// person asks it to try again, as it failed to start there.
export const updateRefused = (update: Update | undefined): boolean => !!update?.availableRefused;

const failureReasons: Partial<Record<UpdateFailureReason, MessageKey>> = {
  [UpdateFailureReason.OPTIONS]: "update.reason.options",
  [UpdateFailureReason.START_FAILED]: "update.reason.startFailed",
  [UpdateFailureReason.CRASHED]: "update.reason.crashed",
  [UpdateFailureReason.WRONG_BUILD]: "update.reason.wrongBuild",
  [UpdateFailureReason.NOT_RUNNABLE]: "update.reason.notRunnable",
  [UpdateFailureReason.TIMED_OUT]: "update.reason.timedOut",
  [UpdateFailureReason.KILLED]: "update.reason.killed",
  [UpdateFailureReason.NO_SPACE]: "update.reason.noSpace",
  [UpdateFailureReason.NO_MEMORY]: "update.reason.noMemory",
  [UpdateFailureReason.SYSTEM]: "update.reason.system",
  [UpdateFailureReason.DOWNLOAD_FAILED]: "update.reason.download",
  [UpdateFailureReason.BAD_PACKAGE]: "update.reason.package",
  [UpdateFailureReason.REPLACE_FAILED]: "update.reason.replace",
  [UpdateFailureReason.NEEDS_UPDATER]: "update.reason.needsUpdater",
  [UpdateFailureReason.NEEDS_BACKUP]: "update.reason.needsBackup",
  [UpdateFailureReason.DECLINED]: "update.reason.declined",
};

// updateFailure words why the release a Node offers is not installed,
// undefined where it has not failed there.
export function updateFailure(update: Update): string | undefined {
  const failure = update.lastFailure;
  if (!failure || !update.available || failure.version !== update.available) return undefined;
  const key = failureReasons[failure.reason];
  return t(failure.required ? "update.requiredNotInstalled" : "update.notInstalled", {
    version: failure.version,
    reason: key ? t(key) : failure.detail,
  });
}

// statusShown says whether a Node's list row says where it is, rather
// than the release it offers: always in the full list; in the pending
// one while it installs, and when this client just asked it to check,
// unless that found a release, as a check that failed may leave the
// one found before offered.
export function statusShown(update: Update, pending: boolean, checked: boolean): boolean {
  if (!pending || installing(update) || updateFailure(update)) return true;
  return checked && (update.state === UpdateState.ERROR || !updateOffered(update));
}

// installing says a Node is on its way to a release it was asked for.
export const installing = (u: Update) =>
  u.state === UpdateState.DOWNLOADING || u.state === UpdateState.READY;

// updateStatus words where the Node is in finding and installing a
// release, and the tone of its mark.
export function updateStatus(
  update: Update,
  ago: (ms: number) => string,
): { text: string; tone: StatusTone; busy: boolean } {
  switch (update.state) {
    case UpdateState.CHECKING:
      return { text: t("update.checking"), tone: "neutral", busy: true };
    case UpdateState.DOWNLOADING:
      return { text: t("update.downloading"), tone: "info", busy: true };
    case UpdateState.READY:
      return {
        text: t(update.restarts ? "update.restarting" : "update.restart"),
        tone: "success",
        busy: update.restarts,
      };
    case UpdateState.ERROR: {
      // A failed install is said in the reader's language; any other error, as
      // of a later check, as the Node told it.
      const detail = update.lastFailure?.detail;
      const failed = detail && update.error.includes(detail) ? updateFailure(update) : undefined;
      return { text: failed ?? update.error, tone: "destructive", busy: false };
    }
  }
  const failure = updateFailure(update);
  if (failure) return { text: failure, tone: "destructive", busy: false };
  if (update.available)
    return {
      text: update.unsupported
        ? t("update.availableElsewhere", { version: update.available, why: update.unsupported })
        : t("update.available", { version: update.available }),
      tone: "info",
      busy: false,
    };
  if (update.unsupported) return { text: update.unsupported, tone: "neutral", busy: false };
  if (!update.checkedMs) return { text: t("update.unchecked"), tone: "neutral", busy: false };
  return {
    text: t("update.current", { when: ago(Number(update.checkedMs)) }),
    tone: "success",
    busy: false,
  };
}

// forceable says whether the Node refused to install because agent turns
// run there or agents are being installed, which a person may override.
export function forceable(error: unknown): boolean {
  return error instanceof Failure && (error.code === "running" || error.code === "installing");
}

// updateError words why a query about updates failed.
export function updateError(error: unknown): string {
  return t("update.failed", { error: error instanceof Error ? error.message : String(error) });
}

// updateOrder is the order "Update all" asks Nodes in: the one this client
// reaches the others through last, as its restart cuts the way to them.
export function updateOrder<T>(nodes: T[], isEntry: (node: T) => boolean): T[] {
  return [...nodes.filter((n) => !isEntry(n)), ...nodes.filter(isEntry)];
}

// updateEach asks each target in turn to install, going on past one that
// refuses or fails. It answers with those that refused for agents at
// work, to ask again with force, and why the others failed: asked with
// force already, a refusal is a failure, not a question to ask again.
export async function updateEach<T>(
  targets: T[],
  install: (target: T) => Promise<unknown>,
  force = false,
): Promise<{ running: T[]; failed: Map<T, string>; uncertain: Map<T, string> }> {
  const running: T[] = [];
  const failed = new Map<T, string>();
  const uncertain = new Map<T, string>();
  for (const target of targets) {
    try {
      await install(target);
    } catch (e) {
      if (!force && forceable(e)) running.push(target);
      else if (e instanceof Failure) failed.set(target, updateError(e));
      else uncertain.set(target, t("update.unconfirmed"));
    }
  }
  return { running, failed, uncertain };
}

function sameFailure(a: UpdateFailure | undefined, b: UpdateFailure | undefined): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  return (
    a.version === b.version &&
    a.built === b.built &&
    a.stage === b.stage &&
    a.reason === b.reason &&
    a.detail === b.detail &&
    a.failedMs === b.failedMs &&
    a.required === b.required &&
    a.refused === b.refused &&
    a.retryMs === b.retryMs
  );
}

export function installationUnconfirmed(update: Update | undefined, before?: Update): boolean {
  if (!update) return true;
  if (
    update.state === UpdateState.CHECKING ||
    update.state === UpdateState.DOWNLOADING ||
    update.state === UpdateState.READY
  ) {
    return false;
  }
  if (!update.available) return false;
  if (!before) return update.state === UpdateState.IDLE && !updateFailure(update);
  if (
    update.version !== before.version ||
    update.built !== before.built ||
    update.available !== before.available ||
    update.availableSha256 !== before.availableSha256 ||
    update.unsupported !== before.unsupported ||
    update.availableRefused !== before.availableRefused ||
    update.checkedMs !== before.checkedMs ||
    update.state !== before.state
  ) {
    return false;
  }
  if (update.state === UpdateState.ERROR && update.error !== before.error) return false;
  return sameFailure(update.lastFailure, before.lastFailure);
}
