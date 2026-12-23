import { t } from "../shared/messages.ts";

export function watchResultLabel(reason: string): string {
  switch (reason) {
    case "skipped":
    case "checked":
    case "matched":
    case "changed":
    case "exited":
    case "expired":
    case "failed":
    case "interrupted":
      return t(`watch.result.${reason}`);
    default:
      return reason;
  }
}
