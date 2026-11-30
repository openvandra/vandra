import { t } from "../shared/messages.ts";

// Failed is a failure as keywire, or the messages kept to send, tell it:
// its code says what it was, its message is for logs.
export type Failed = { code?: string | undefined; message: string };

// uploadFailure words a failure to send a file, by its code, naming the
// machine it was for if machine is given; undefined for one it does not
// know.
export function uploadFailure(f: Failed, machine = ""): string | undefined {
  switch (f.code) {
    case "full":
      return machine ? t("files.full", { name: machine }) : t("files.fullUnnamed");
    case "too_large":
      return t("files.tooLarge");
    case "changed":
      return t("files.changed");
    case "lost":
      return t("files.lost", { name: f.message });
  }
  return undefined;
}
