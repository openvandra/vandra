import { LockIcon } from "@hugeicons/core-free-icons";
import type { Remote } from "@openvandra/keywire/state";
import { decodeHttps, HTTPS } from "@vandra/app";
import { useCollection } from "../node/hooks.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { AccessRow } from "./AccessRow.tsx";
import { urlHost } from "./relays.ts";

export function HttpsServing({ client, node }: { client: Remote; node?: string | undefined }) {
  const rows = useCollection(client, HTTPS);
  const row = rows?.find((r) => r.id === HTTPS);
  const https = row && decodeHttps(row.data);
  const masked = useMasking();
  return (
    <AccessRow
      icon={LockIcon}
      title={t("https.title")}
      value={rows && (https?.listen && https.url ? urlHost(https.url, true) : t("https.off"))}
      tone={https?.error ? "destructive" : https?.listen ? "success" : "neutral"}
      status={privateText(https?.error ?? "", masked) || undefined}
      route={{ kind: "devices", page: "https", ...(node ? { node } : {}) }}
    />
  );
}
