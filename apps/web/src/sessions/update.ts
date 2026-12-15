import { Failure } from "@bowl42/keywire/state";
import { type Update, UpdateState } from "@vandra/app";
import type { StatusTone } from "@/components/status-mark";
import { t } from "../shared/messages.ts";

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
    case UpdateState.ERROR:
      return { text: update.error, tone: "destructive", busy: false };
  }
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
): Promise<{ running: T[]; failed: Map<T, string> }> {
  const running: T[] = [];
  const failed = new Map<T, string>();
  for (const target of targets) {
    try {
      await install(target);
    } catch (e) {
      if (!force && forceable(e)) running.push(target);
      else failed.set(target, updateError(e));
    }
  }
  return { running, failed };
}
