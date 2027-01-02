import type { AppAreaItem, AppAreaSection } from "agentui/native";
import type { JSX } from "nsh";
import type { NetworkPage } from "./client/network-settings.ts";
import type { Page } from "./client/page-history.ts";
import { t } from "./views/messages.ts";

export type AreaSection = {
  label?: string;
  items: (Omit<AppAreaItem, "icon" | "count"> & {
    icon?: AppAreaItem["icon"];
    mark?: JSX.Element;
    count?: number;
    disabled?: boolean;
    onSelect: () => void;
  })[];
};

export function areaRows(sections: AreaSection[]): AppAreaSection[] {
  return sections.map((section) => ({
    id: section.label ?? section.items[0].id,
    label: section.label,
    items: section.items.map(({ id, label, current, icon, count, mark }) => ({
      id,
      label,
      current,
      count: count?.toString(),
      icon,
      drawnIcon: !!mark,
    })),
  }));
}

export type AreaMachine = {
  id: string;
  name: string;
  os?: string;
};

export function areaNavigation(props: {
  page: Page;
  networkPage: NetworkPage;
  nodeId: string;
  nodeName: string;
  nodeOS?: string;
  machines?: readonly AreaMachine[];
  archivedCount?: number;
  onPage: (page: Exclude<Page, "new">) => void;
  onMachine: (id: string) => void;
  onNetwork: (page: NetworkPage) => void;
}): { title: string; sections: AreaSection[] } | undefined {
  const settings =
    ["settings", "archive", "voice", "defaults", "exits"].includes(props.page) ||
    (props.page === "network-settings" && props.networkPage === "updates");
  if (settings)
    return {
      title: "Settings",
      sections: [
        {
          label: "App",
          items: [
            {
              id: "general",
              label: "General",
              icon: "SlidersHorizontal",
              current: props.page === "settings",
              onSelect: () => props.onPage("settings"),
            },
            {
              id: "archive",
              label: t("archive.title"),
              icon: "Clock01",
              current: props.page === "archive",
              count: props.archivedCount || undefined,
              onSelect: () => props.onPage("archive"),
            },
            {
              id: "updates",
              label: "Updates",
              icon: "Refresh",
              current: props.page === "network-settings",
              onSelect: () => props.onNetwork("updates"),
            },
          ],
        },
        {
          label: "Network",
          items: [
            {
              id: "exits",
              label: "Exits",
              icon: "CloudServer",
              current: props.page === "exits",
              onSelect: () => props.onPage("exits"),
            },
            {
              id: "speech",
              label: "Speech recognition",
              icon: "Mic01",
              current: props.page === "voice",
              onSelect: () => props.onPage("voice"),
            },
            {
              id: "defaults",
              label: "Agent-started sessions",
              icon: "Robot01",
              current: props.page === "defaults",
              onSelect: () => props.onPage("defaults"),
            },
          ],
        },
      ],
    };
  if (
    ["machines", "machine", "network", "devices", "pair-device", "network-settings"].includes(
      props.page,
    )
  ) {
    const machines: readonly AreaMachine[] = props.machines?.length
      ? props.machines
      : props.nodeId || props.nodeName
        ? [{ id: props.nodeId, name: props.nodeName, os: props.nodeOS }]
        : [];
    const onMachinePage =
      props.page === "machine" ||
      (props.page === "network-settings" &&
        ["lan", "https", "password"].includes(props.networkPage));
    return {
      title: "Network",
      sections: [
        {
          items: [
            {
              id: "all",
              label: "All machines",
              current: props.page === "machines",
              onSelect: () => props.onPage("machines"),
            },
          ],
        },
        {
          label: "Machines",
          items: [
            ...machines.map((machine) => ({
              id: `machine:${machine.id}`,
              label: machine.name || machine.id,
              icon: (machine.os === "macos" || machine.os === "ios"
                ? "Apple"
                : "Computer") as AppAreaItem["icon"],
              current: onMachinePage && machine.id === props.nodeId,
              onSelect: () => props.onMachine(machine.id),
            })),
            {
              id: "add",
              label: "Add a machine",
              icon: "PlusSign",
              current: props.page === "network-settings" && props.networkPage === "add",
              onSelect: () => props.onNetwork("add"),
            },
          ],
        },
        {
          items: [
            {
              id: "network",
              label: "Devices & relays",
              icon: "CloudServer",
              current:
                ["network", "devices", "pair-device"].includes(props.page) ||
                (props.page === "network-settings" &&
                  ["pair", "relays", "name"].includes(props.networkPage)),
              onSelect: () => props.onPage("network"),
            },
          ],
        },
      ],
    };
  }
  return undefined;
}
