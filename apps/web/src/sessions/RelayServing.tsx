import { GlobeIcon } from "@hugeicons/core-free-icons";
import type { Remote } from "@openvandra/keywire/state";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { AccessRow } from "./AccessRow.tsx";
import { relayLinks } from "./relays.ts";
import { useRelays } from "./useRelays.ts";

// RelayServing is how this Node is connected to the Network's relays,
// which are set for the whole Network on their own page.
export function RelayServing({ client }: { client: Remote }) {
  const { relays, error } = useRelays(client);
  const { count, connected, tone } = relayLinks(relays, Boolean(error));
  const masked = useMasking();
  return (
    <AccessRow
      icon={GlobeIcon}
      title={t("relay.title")}
      value={
        relays === undefined && !error
          ? undefined
          : count
            ? t("relay.links", { n: connected, m: count })
            : t("relay.off")
      }
      tone={tone}
      status={
        privateText(
          error || (!connected && relays?.states.find((state) => state.lastError)?.lastError) || "",
          masked,
        ) || undefined
      }
      route={{ kind: "relays" }}
    />
  );
}
