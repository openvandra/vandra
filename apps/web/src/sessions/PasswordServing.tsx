import type { Remote } from "@bowl42/keywire/state";
import { LockPasswordIcon } from "@hugeicons/core-free-icons";
import { decodePassword, PASSWORD } from "@vandra/app";
import { useCollection } from "../node/hooks.ts";
import { t } from "../shared/messages.ts";
import { AccessRow } from "./AccessRow.tsx";

export function PasswordServing({ client, node }: { client: Remote; node?: string | undefined }) {
  const rows = useCollection(client, PASSWORD);
  const row = rows?.find((r) => r.id === PASSWORD);
  const on = row ? decodePassword(row.data).enabled : false;
  return (
    <AccessRow
      icon={LockPasswordIcon}
      title={t("password.title")}
      value={rows && (on ? t("password.on") : t("password.off"))}
      tone={on ? "success" : "neutral"}
      route={{ kind: "devices", page: "password", ...(node ? { node } : {}) }}
    />
  );
}
