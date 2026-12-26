import { Wifi01Icon } from "@hugeicons/core-free-icons";
import type { Remote } from "@openvandra/keywire/state";
import { decodeLan, LAN } from "@vandra/app";
import { useCollection } from "../node/hooks.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { AccessRow } from "./AccessRow.tsx";
import { lanUrls } from "./devices.ts";
import { urlHost } from "./relays.ts";

export function LanServing({ client, node }: { client: Remote; node?: string | undefined }) {
  const rows = useCollection(client, LAN);
  const row = rows?.find((r) => r.id === LAN);
  const lan = row && decodeLan(row.data);
  const urls = lan?.urls ?? [];
  const first = urls[lanUrls(urls).primary[0] ?? 0];
  const masked = useMasking();
  return (
    <AccessRow
      icon={Wifi01Icon}
      title={t("lan.title")}
      value={rows && (lan?.enabled && first ? urlHost(first) : t("lan.off"))}
      tone={lan?.error ? "destructive" : lan?.enabled ? "success" : "neutral"}
      status={privateText(lan?.error ?? "", masked) || undefined}
      route={{ kind: "devices", page: "lan", ...(node ? { node } : {}) }}
    />
  );
}
