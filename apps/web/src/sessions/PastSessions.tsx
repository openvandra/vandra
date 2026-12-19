import { GitBranchIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  type Agent,
  type AppCommands,
  newId,
  type PastSession,
  type SessionUsage,
} from "@vandra/app";
import { useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { ConversationStatusMark } from "@/components/agent-app/conversation-status";
import { Button } from "@/components/ui/button";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemLink,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { MaskedText, useMasking } from "../shared/Masked.tsx";
import { getMessageLocale, t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { agentIcon } from "./agentIcon.tsx";
import { navigate } from "./route.ts";
import { UnarchiveButton } from "./UnarchiveButton.tsx";
import { money, total } from "./usage.ts";

const units: [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 365 * 86400],
  ["month", 30 * 86400],
  ["week", 7 * 86400],
  ["day", 86400],
  ["hour", 3600],
  ["minute", 60],
];

// relative words how long ago ms was, in the reader's language: "3 hours
// ago". A time past now, from a page's now gone stale or another clock, is
// now.
export function relative(
  ms: number,
  now = Date.now(),
  locale: string = getMessageLocale(),
  style: Intl.RelativeTimeFormatStyle = "long",
): string {
  const ago = new Intl.RelativeTimeFormat(locale, { numeric: "auto", style });
  const sec = Math.min(ms - now, 0) / 1000;
  const [unit, size] = units.find(([, size]) => Math.abs(sec) >= size) ?? ["minute", 60];
  return ago.format(Math.round(sec / size), unit);
}

// PastSessions lists what the agents did in a project outside Vandra, or
// before it, for a session to go on with in place or as a copy.
export function PastSessions({
  past,
  agents,
  node,
  commands,
  usage,
  title = t("past.title"),
  id,
}: {
  past: PastSession[];
  id?: string;
  title?: string;
  agents: Agent[];
  node?: string;
  commands: AppCommands;
  usage: Map<string, SessionUsage>;
}) {
  const masked = useMasking();
  const [error, setError] = useState("");
  // starting is the entry being opened, so a second click makes no second
  // conversation of it.
  const [starting, setStarting] = useState("");
  if (past.length === 0) return null;
  // Opening an entry shows what was said, to read, and a message goes on
  // with it in place. Forking leaves it as it was.
  const start = async (h: PastSession, fork: boolean) => {
    if (starting) return;
    // Opened to read before: it is that conversation.
    if (h.session && !fork) {
      navigate({ kind: "conversation", id: h.session, ...(node ? { node } : {}) });
      return;
    }
    setStarting(h.id);
    const id = newId();
    const out = await (fork
      ? commands.continuePast(id, h.id, true)
      : commands.viewPast(id, h.id)
    ).finally(() => setStarting(""));
    if (!out.accepted) {
      setError(t("command.rejected", { message: out.message }));
      return;
    }
    navigate({ kind: "conversation", id, ...(node ? { node } : {}) });
  };
  return (
    <AgentAppProjectSection title={title} id={id}>
      {error && <FieldError>{error}</FieldError>}
      {/* Columns: cost, time, then its status and actions. */}
      <ItemGroup columns={3}>
        {past.map((h) => {
          const agent = agents.find((a) => a.id === h.agent);
          const title = h.title || t("session.untitled");
          const spent = total(usage.get(h.id)?.models ?? []);
          // The second line names the branch, or else the worktree, and
          // what became of its directory; a row with none of them is one line.
          const branch = h.branch || (h.checkout ? h.cwd.split(/[/\\]/).at(-1) : "");
          return (
            <Item key={h.id} role="listitem" size="compact" data-slot="past-session">
              <ItemMedia
                variant="icon"
                className="text-muted-foreground"
                title={agent?.name || h.agent}
              >
                {agentIcon(h.agent)}
              </ItemMedia>
              <ItemContent>
                <ItemTitle>
                  <ItemLink
                    render={<button type="button" disabled={starting === h.id} />}
                    onClick={() => void start(h, false)}
                    className="cursor-pointer"
                  >
                    <MaskedText value={title} />
                  </ItemLink>
                </ItemTitle>
                {(branch || h.removed) && (
                  <ItemDescription className="flex min-w-0 items-center gap-3 text-xs">
                    {branch && (
                      <span className="flex min-w-0 items-center gap-1">
                        <HugeiconsIcon
                          icon={GitBranchIcon}
                          strokeWidth={2}
                          className="size-3 shrink-0"
                        />
                        <span className="truncate">{masked ? "***" : branch}</span>
                      </span>
                    )}
                    {h.removed && (
                      <span className="shrink-0">
                        {t(h.checkout ? "removed.worktree" : "removed.title")}
                      </span>
                    )}
                  </ItemDescription>
                )}
              </ItemContent>
              <ItemMeta className="max-sm:hidden">
                {spent.requests > spent.unpriced ? money(spent.cost) : ""}
              </ItemMeta>
              <ItemMeta>{relative(Number(h.updatedMs))}</ItemMeta>
              <ItemActions>
                {h.elsewhere?.busy && (
                  <ConversationStatusMark status="running" label={t("projects.running")} />
                )}
                {h.session && agent && !agent.terminal && (
                  <UnarchiveButton title={title} commands={commands} session={h.session} />
                )}
                {/* Only the agent's own record of it can be forked. */}
                {h.native && !agent?.terminal && (
                  <Button
                    variant="ghost"
                    size="xs"
                    aria-label={t("past.forkTitle", { title: masked ? "***" : title })}
                    onClick={() => void start(h, true)}
                  >
                    {t("past.fork")}
                  </Button>
                )}
              </ItemActions>
            </Item>
          );
        })}
      </ItemGroup>
    </AgentAppProjectSection>
  );
}
