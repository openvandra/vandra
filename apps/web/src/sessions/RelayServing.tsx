import type { Remote } from "@bowl42/keywire/state";
import { GlobeIcon } from "@hugeicons/core-free-icons";
import { t } from "../shared/messages.ts";
import { AccessRow } from "./AccessRow.tsx";
import { relayLinks } from "./relays.ts";
import { useRelays } from "./useRelays.ts";

// RelayServing is how this Node is connected to the Network's relays,
// which are set for the whole Network on their own page.
export function RelayServing({ client }: { client: Remote }) {
  const { relays, error } = useRelays(client);
  const { count, connected, tone } = relayLinks(relays, Boolean(error));
  return (
    <AccessRow
      icon={GlobeIcon}
      title={t("relay.title")}
      value={
        relays === undefined && !error
          ? undefined
          : count
            ? t("relay.links", { n: String(connected), m: String(count) })
            : t("relay.off")
      }
      tone={tone}
      status={
        error ||
        (!connected && relays?.states.find((state) => state.lastError)?.lastError) ||
        undefined
      }
      route={{ kind: "relays" }}
    />
  );
}
