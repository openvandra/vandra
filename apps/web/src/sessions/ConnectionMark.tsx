import {
  ArrowDataTransferHorizontalIcon,
  GlobeIcon,
  Route01Icon,
  Wifi01Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon, type IconSvgElement } from "@hugeicons/react";
import type { NodePath } from "@openvandra/keywire";
import type { RemoteState } from "@openvandra/keywire/state";
import { StatusMark, type StatusTone } from "@/components/status-mark";
import { useRtt } from "../node/latency.ts";
import type { NodeClient } from "../node/nodes.ts";
import { Masked } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";

type ConnectionState = RemoteState | "connecting" | "disconnected";

const tone: Record<ConnectionState, StatusTone> = {
  waiting: "warning",
  connecting: "warning",
  disconnected: "warning",
  connected: "success",
  closed: "destructive",
};

// ConnectionMark says how the connection to the Node is.
function ConnectionMark({
  state,
  path,
  rtt = 0,
}: {
  state: ConnectionState;
  path?: NodePath | undefined;
  rtt?: number;
}) {
  const label =
    state === "connected" && path && path !== "direct"
      ? t(`connection.${path}`)
      : t(`connection.${state === "waiting" ? "connecting" : state}`);
  return (
    <StatusMark
      role="status"
      tone={tone[state]}
      busy={state === "waiting" || state === "connecting"}
      label={
        state === "connected" && rtt > 0
          ? t("connection.latency", { label, rtt: Math.max(1, Math.round(rtt)) })
          : label
      }
    />
  );
}

// NodeConnectionMark is a Node's ConnectionMark, its RTT followed on its own.
export function NodeConnectionMark({
  node,
  state = node.entry.state,
}: {
  node: NodeClient;
  state?: RemoteState;
}) {
  const rtt = useRtt(node.latency, node.entry.key);
  // A Node tried and not reached is being reconnected to, not reached for
  // the first time.
  const shown = state === "waiting" && node.entry.retries > 0 ? "disconnected" : state;
  return <ConnectionMark state={shown} path={node.entry.path} rtt={rtt} />;
}

// NodePathLabel says in words how the Node is reached: its path, what
// carries it and its RTT.
// carriers, the icons of where each path goes: as the settings that
// serve it show the local network and a Relay.
const carriers: Record<NodePath, IconSvgElement> = {
  direct: Wifi01Icon,
  "peer-to-peer": ArrowDataTransferHorizontalIcon,
  forwarded: Route01Icon,
  relayed: GlobeIcon,
};

export function NodePathLabel({ node, icon = false }: { node: NodeClient; icon?: boolean }) {
  const { entry } = node;
  const rtt = useRtt(node.latency, entry.key);
  if (entry.state !== "connected" || !entry.path) return null;
  const method = t(`nodes.${entry.path}`);
  const describe = (via?: string) => {
    const path = via ? t("nodes.via", { path: method, via }) : method;
    return rtt > 0 ? t("nodes.latency", { path, rtt: Math.max(1, Math.round(rtt)) }) : path;
  };
  let label: React.ReactNode = describe(entry.via);
  if (entry.path === "forwarded" && entry.via) {
    // Only the forwarder's name owns the reveal. Latency changes independently.
    const [before, after] = describe("{via}").split("{via}");
    label = (
      <>
        {before}
        <Masked value={entry.via} />
        {after}
      </>
    );
  }
  return icon ? (
    <span className="inline-flex min-w-0 items-center gap-1">
      <HugeiconsIcon icon={carriers[entry.path]} strokeWidth={2} className="size-4 shrink-0" />
      <span className="break-all">{label}</span>
    </span>
  ) : (
    <span className="break-all">{label}</span>
  );
}
