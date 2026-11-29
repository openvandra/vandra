import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import type { AgentAppPanelTriggerState } from "@/components/agent-app/agent-app";
import { useAgentAppLayout } from "@/components/agent-app/agent-app";
import { useSidebar } from "@/components/ui/sidebar";
import type { NodeClient } from "../node/nodes.ts";
import { useBackForward } from "../shared/backForward.ts";
import { type BarAction, type BarState, barMenu } from "../shared/barMessage.ts";
import type { Scheme } from "../shared/colorScheme.ts";
import { enterSends } from "../shared/enterKey.ts";
import { t } from "../shared/messages.ts";
import { onBarAction, showBar } from "../shared/shellBar.ts";
import { colorScheme } from "../shared/theme.ts";
import type { Area } from "./area.ts";
import { projectsShown, projectsTap } from "./barProjects.ts";
import { RailUpdates } from "./RailUpdates.tsx";
import { navigate, type Route } from "./route.ts";
import { useEnterSends } from "./useEnterSends.ts";

// ShellBar puts the workspace's buttons in the iOS app's vertical bar,
// where the phone has one: it tells the app what they show, and does
// what is tapped. It draws only the updates' list, opened from the bar's
// menu.
export function ShellBar({
  area,
  projectPage,
  panel,
  nodes,
  entryKey,
}: {
  area: Area;
  // Where the projects button goes (barProjects.ts): null, here.
  projectPage: Route | null;
  panel: AgentAppPanelTriggerState | null;
  nodes: NodeClient[];
  entryKey: string;
}) {
  const { phone } = useAgentAppLayout();
  const { open, setOpen, openMobile, setOpenMobile } = useSidebar();
  const here = projectPage === null;
  const shown = projectsShown({ phone, here, sheet: openMobile, docked: open });
  const backForward = useBackForward();
  const scheme = useSyncExternalStore(colorScheme.subscribe, () => colorScheme.scheme);
  const sends = useEnterSends();
  const [waiting, setWaiting] = useState(0);
  const [updates, setUpdates] = useState(false);

  useEffect(() => {
    const state: BarState = {
      area,
      projects: shown,
      panel: panel ? (panel.open ? "open" : "closed") : "none",
      ...(panel?.count ? { pages: panel.count } : {}),
      back: backForward.back,
      forward: backForward.forward,
      update: waiting > 0,
      dark: document.documentElement.classList.contains("dark"),
      menu: barMenu({ scheme, sends, update: waiting > 0 }).map((item) => ({
        ...item,
        label: item.id.startsWith("scheme.")
          ? t(`scheme.option.${item.id.slice("scheme.".length) as Scheme}`)
          : t(menuLabels[item.id as keyof typeof menuLabels]),
      })),
    };
    showBar(state);
  }, [area, shown, panel, backForward.back, backForward.forward, waiting, scheme, sends]);

  const act = useCallback(
    (action: BarAction) => {
      switch (action.do) {
        case "area":
          if (action.area !== "projects") {
            setOpenMobile(false);
            navigate({ kind: action.area });
            return;
          }
          {
            // Elsewhere, its page (barProjects.ts); on a project's page
            // or a conversation, the conversations' list (a sheet beside
            // the bar on a phone, docked wider), and again, it goes.
            const tap = projectsTap({ phone, here, sheet: openMobile, docked: open });
            if (tap === "go" && projectPage) {
              setOpenMobile(false);
              navigate(projectPage);
              return;
            }
            if (phone) {
              if (tap === "hide") keepFieldsUnfocused();
              setOpenMobile(tap === "show");
            } else setOpen(tap === "show");
            if (tap === "show") showCurrentConversation();
          }
          return;
        case "panel":
          panel?.toggle();
          return;
        case "back":
          window.history.back();
          return;
        case "forward":
          window.history.forward();
          return;
        case "menu":
          setOpenMobile(false);
          if (action.item === "providers" || action.item === "sharing")
            navigate({ kind: action.item });
          else if (action.item.startsWith("scheme."))
            colorScheme.set(action.item.slice("scheme.".length) as Scheme);
          else if (action.item === "enterSends") enterSends.set(!sends);
          else if (action.item === "update") setUpdates(true);
      }
    },
    [here, open, openMobile, panel, phone, projectPage, sends, setOpen, setOpenMobile],
  );
  useEffect(() => onBarAction(act), [act]);

  return (
    <RailUpdates
      nodes={nodes}
      entryKey={entryKey}
      bar={false}
      dialog={{ open: updates, onOpenChange: setUpdates }}
      onWaiting={setWaiting}
    />
  );
}

const menuLabels = {
  providers: "providers.title",
  sharing: "sharing.title",
  enterSends: "enter.sends",
  update: "updates.title",
} as const;

// showCurrentConversation scrolls the list, as it opens, to the
// conversation the page shows, where it is far down the list. The list
// is drawn after the tap, so it is looked for over the next frames.
function showCurrentConversation(frames = 30) {
  requestAnimationFrame(() => {
    const row = document.querySelector(
      '[data-sidebar="sidebar"] [data-slot="conversation"] [aria-current="page"]',
    );
    if (row) row.scrollIntoView({ block: "center" });
    else if (frames > 0) showCurrentConversation(frames - 1);
  });
}

// keepFieldsUnfocused keeps the sheet, closed from the bar, from giving
// the focus to the page's first field as it goes (base-ui's, where what
// had the focus is the main area, not focusable by Tab): its keyboard
// would come up, and the bar go, unasked. Only that first focus, in the
// time the sheet takes to go.
function keepFieldsUnfocused() {
  const done = () => {
    clearTimeout(timer);
    document.removeEventListener("focusin", blur, true);
  };
  const blur = (event: FocusEvent) => {
    done();
    const field = event.target;
    if (field instanceof HTMLElement && field.matches("input, textarea, [contenteditable=true]"))
      field.blur();
  };
  const timer = setTimeout(done, 1000);
  document.addEventListener("focusin", blur, true);
}
