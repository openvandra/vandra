import { CommandLineIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { newId, openTerminal, openWorkspaceTerminal } from "@vandra/app";
import { lazy, Suspense, useEffect, useState } from "react";
import type { BrowserPage, useBrowser } from "@/components/browser";
import { toast } from "@/components/ui/toast";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { terminalExitStatus } from "../shared/terminalProtocol.ts";
import type { TerminalConnectOptions } from "./SessionTerminal.tsx";

const SessionTerminal = lazy(() => import("./SessionTerminal.tsx"));
const icon = <HugeiconsIcon icon={CommandLineIcon} strokeWidth={2} />;
type Shell = { id: string; number: number };
type Browser = ReturnType<typeof useBrowser>;
type TerminalPage = BrowserPage & { closeShell: () => Promise<void> };

export function closePanelTab(browser: Browser, tabId: string) {
  const tab = browser.state.tabs.find((item) => item.id === tabId);
  const page = tab?.pages[tab.index];
  browser.close(tabId);
  if (page && "closeShell" in page && typeof page.closeShell === "function") {
    void page.closeShell().catch((err: unknown) => toast.add({ title: privateText(String(err)) }));
  }
}

function terminalPage(
  client: Remote,
  session: string,
  id: string,
  update: Browser["update"],
  number?: number,
): TerminalPage {
  let creation: Promise<void> | undefined;
  let closing = false;
  let title = number === undefined ? t("terminal.new") : t("terminal.number", { number });
  const start = async () => {
    const channel = await openWorkspaceTerminal(client, session, id, true);
    try {
      const screen = await channel.next();
      number = screen.terminals?.items.find((item) => item.id === id)?.number;
    } finally {
      channel.end();
    }
  };
  const connect = async () => {
    if (number === undefined && !closing) {
      creation ??= start().catch((err: unknown) => {
        creation = undefined;
        throw err;
      });
      await creation;
    }
    return openWorkspaceTerminal(client, session, id, false);
  };
  const page: TerminalPage = {
    async closeShell() {
      closing = true;
      if (!creation && number === undefined) return;
      await creation;
      const channel = await openWorkspaceTerminal(client, session, id, false);
      try {
        if (!(await channel.next()).running) return;
        await channel.send({ case: "stop", value: true });
        while ((await channel.next()).running) {
          // The Node reports the final snapshot after the process exits.
        }
      } finally {
        channel.end();
      }
    },
    id: `terminal:${session}:${id}`,
    title,
    icon,
    toolbar: false,
    content: {
      type: "custom",
      element: (
        <Suspense>
          <SessionTerminal
            key={id}
            connect={connect}
            onScreen={(screen) => {
              if (number === undefined) return;
              const label = t("terminal.number", { number });
              const next = screen.running ? label : `${label} · ${t("terminal.closed")}`;
              if (next === title) return;
              title = next;
              update({ ...page, title });
            }}
          />
        </Suspense>
      ),
    },
  };
  return page;
}

export function agentTerminalPage(
  client: Remote,
  session: string,
  update?: (page: BrowserPage) => void,
): BrowserPage {
  let title = t("terminal.agent");
  const connect = ({ cols, rows, observe, history, resumed, display }: TerminalConnectOptions) =>
    openTerminal(client, { session, native: true, cols, rows, observe, history, resumed, display });
  const page: BrowserPage = {
    id: `agent-terminal:${session}`,
    title,
    icon,
    toolbar: false,
    content: {
      type: "custom",
      element: (
        <Suspense>
          <SessionTerminal
            key={`agent:${session}`}
            connect={connect}
            native
            keepScrollback
            initialSize
            canObserve
            onScreen={(screen) => {
              const label = t("terminal.agent");
              const exit = terminalExitStatus(screen.reason, screen.exitCode, true, screen.signal);
              const suffix =
                exit.key === "terminal.exitedCode"
                  ? t(exit.key, exit.params)
                  : exit.key === "terminal.signaledNum"
                    ? t(exit.key, exit.params)
                    : t(exit.key);
              const next = screen.running ? label : `${label} · ${suffix}`;
              if (next === title) return;
              title = next;
              update?.({ ...page, title });
            }}
          />
        </Suspense>
      ),
    },
  };
  return page;
}

export function useTerminalStart(
  client: Remote,
  session: string | undefined,
  browser: Browser,
  liveAgentTerminal = false,
) {
  const [list, setList] = useState<{ client: Remote; session: string; items: Shell[] }>();
  useEffect(() => {
    if (!session) return;
    let live = true;
    let channel: Awaited<ReturnType<typeof openWorkspaceTerminal>> | undefined;
    void (async () => {
      try {
        channel = await openWorkspaceTerminal(client, session, "", false);
        while (live) {
          const screen = await channel.next();
          if (live && screen.terminals) setList({ client, session, items: screen.terminals.items });
        }
      } catch (err) {
        if (live) toast.add({ title: privateText(String(err)) });
      } finally {
        channel?.end();
      }
    })();
    return () => {
      live = false;
      channel?.end();
    };
  }, [client, session]);
  const agentAction =
    session && liveAgentTerminal
      ? [
          {
            id: "agent-terminal",
            label: t("terminal.agent"),
            icon,
            onSelect: () => browser.navigate(agentTerminalPage(client, session, browser.update)),
          },
        ]
      : [];
  return {
    actions: session
      ? [
          ...agentAction,
          {
            id: "new-terminal",
            label: t("terminal.new"),
            icon,
            onSelect: () =>
              browser.navigate(terminalPage(client, session, newId(), browser.update)),
          },
        ]
      : [],
    pages: [
      ...(session && liveAgentTerminal ? [agentTerminalPage(client, session, browser.update)] : []),
      ...(session && list?.client === client && list.session === session
        ? list.items.map(({ id, number }) =>
            terminalPage(client, session, id, browser.update, number),
          )
        : []),
    ],
  };
}
