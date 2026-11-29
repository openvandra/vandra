import type { Remote } from "@bowl42/keywire/state";
import { StatusMark } from "@/components/status-mark";
import { t } from "../shared/messages.ts";
import { networkTone } from "./network.ts";
import { relayLinks } from "./relays.ts";
import { useRelays } from "./useRelays.ts";

// NetworkMark ends the Network's row in the sidebar: how many machines
// this device reaches, and whether its entry Node is connected to the
// relays.
export function NetworkMark({
  client,
  machines,
}: {
  client: Remote;
  machines: { reached: boolean }[];
}) {
  const { relays, error } = useRelays(client);
  const links = relayLinks(relays, Boolean(error));
  const reached = machines.filter((m) => m.reached).length;
  const label = [
    t("network.tone", { reached: String(reached), machines: String(machines.length) }),
    error ||
      (links.count
        ? t("relay.links", { n: String(links.connected), m: String(links.count) })
        : t("relay.off")),
  ].join(" · ");
  return <StatusMark role="status" tone={networkTone(machines, links.tone)} label={label} />;
}
