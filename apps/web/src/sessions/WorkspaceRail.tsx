import {
  ChartColumnIcon,
  CloudServerIcon,
  Folder01Icon,
  LaptopPhoneSyncIcon,
  MenuCollapseIcon,
  Settings01Icon,
  Share01Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { useAgentAppLayout } from "@/components/agent-app/agent-app";
import {
  AgentAppRail,
  AgentAppRailBrand,
  AgentAppRailFooter,
  AgentAppRailItem,
} from "@/components/agent-app/agent-app-rail";
import type { NodeClient } from "../node/nodes.ts";
import { BrandMark } from "../shared/BrandMark.tsx";
import { useMessages } from "../shared/useMessages.ts";
import type { Area } from "./area.ts";
import { PageLink } from "./PageLink.tsx";
import { PhoneInvite } from "./PhoneInvite.tsx";
import { type Handoff, RailHandoff } from "./RailHandoff.tsx";
import { RailLanguage } from "./RailLanguage.tsx";
import { RailMore } from "./RailMore.tsx";
import { RailUpdates } from "./RailUpdates.tsx";
import type { Route } from "./route.ts";
import { SchemeToggle } from "./SchemeToggle.tsx";

// WorkspaceRail is the app's areas and, at its foot, the settings, the colour scheme and,
// with invite, a way to connect a phone, or to go on with handoff there;
// on a touch screen, a menu with what Enter does too. As a bar at a sidebar's foot it shows every
// area too, as icons alone where their names have no room.
export function WorkspaceRail({
  area,
  labels,
  onLabelsChange,
  invite,
  handoff,
  nodes,
  entryKey,
}: {
  area: Area;
  labels: boolean;
  onLabelsChange: (shown: boolean) => void;
  // nodes are those whose releases the rail offers to install, through
  // entryKey's last.
  nodes: NodeClient[];
  entryKey: string;
  invite?: Remote;
  handoff?: Handoff | undefined;
}) {
  const t = useMessages();
  const layout = useAgentAppLayout();
  const bar = layout.phone || layout.railInSidebar;
  const setup: { to: Route; label: string; current: boolean; icon: typeof LaptopPhoneSyncIcon }[] =
    [
      {
        to: { kind: "providers" },
        label: t("providers.title"),
        current: area === "providers",
        icon: CloudServerIcon,
      },
      {
        to: { kind: "devices" },
        label: t("network.title"),
        current: area === "devices",
        icon: LaptopPhoneSyncIcon,
      },
    ];
  return (
    <AgentAppRail
      label={t("app.areas")}
      header={
        <AgentAppRailBrand label={t("app.title")}>
          <BrandMark state="still" size={24} />
        </AgentAppRailBrand>
      }
    >
      <PageLink
        to={{ kind: "new" }}
        current={area === "projects"}
        icon={<HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />}
      >
        {t("projects.title")}
      </PageLink>
      {setup.map((p) => (
        <PageLink
          key={p.label}
          to={p.to}
          current={p.current}
          icon={<HugeiconsIcon icon={p.icon} strokeWidth={2} />}
        >
          {p.label}
        </PageLink>
      ))}
      <PageLink
        to={{ kind: "sharing" }}
        current={area === "sharing"}
        icon={<HugeiconsIcon icon={Share01Icon} strokeWidth={2} />}
      >
        {t("sharing.title")}
      </PageLink>
      <PageLink
        to={{ kind: "usage" }}
        current={area === "usage"}
        icon={<HugeiconsIcon icon={ChartColumnIcon} strokeWidth={2} />}
      >
        {t("usage.title")}
      </PageLink>
      <AgentAppRailFooter>
        {!bar && !layout.book && (
          <AgentAppRailItem
            icon={<HugeiconsIcon icon={MenuCollapseIcon} strokeWidth={2} />}
            label={t(labels ? "rail.hideLabels" : "rail.showLabels")}
            onClick={() => onLabelsChange(!labels)}
          />
        )}
        <RailUpdates nodes={nodes} entryKey={entryKey} bar={bar} />
        <PageLink
          to={{ kind: "settings" }}
          current={area === "settings"}
          icon={<HugeiconsIcon icon={Settings01Icon} strokeWidth={2} />}
        >
          {t("settings.title")}
        </PageLink>
        <RailLanguage />
        {bar ? (
          <RailMore invite={invite} bar />
        ) : (
          <>
            <SchemeToggle />
            {invite &&
              (handoff ? <RailHandoff handoff={handoff} /> : <PhoneInvite client={invite} />)}
            <RailMore invite={invite} />
          </>
        )}
      </AgentAppRailFooter>
    </AgentAppRail>
  );
}
