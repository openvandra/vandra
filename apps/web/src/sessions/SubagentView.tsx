import type { Remote } from "@openvandra/keywire/state";
import { type Agent, type Provider, type Session, SubagentState } from "@vandra/app";
import { useMemo } from "react";
import { AgentAppColumn, AgentAppDock, AgentAppHeader } from "@/components/agent-app/agent-app";
import type { AppProject } from "@/components/agent-app/project-picker";
import {
  MessageScroller,
  MessageScrollerContent,
  MessageScrollerItem,
  MessageScrollerProvider,
  MessageScrollerViewport,
} from "@/components/ui/message-scroller";
import { contentLang } from "../shared/contentLang.ts";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { MaskedText, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { sessionTitle } from "./projects.ts";
import { SubagentSteps, SubagentsContext } from "./Subagent.tsx";
import { subagentModelLabel, subagentTitle } from "./subagents.ts";
import { noAsks, parts } from "./TurnView.tsx";

// SubagentView shows, to read, what one of session's agent's subagents
// did, live while it runs. Nothing is sent to it: its conversation's agent
// runs it.
export function SubagentView({
  client,
  session,
  call,
  parentHref,
  agent,
  providers,
  project,
  projectHref,
}: {
  client: Remote;
  session: Session;
  call: string;
  parentHref: string;
  agent: Agent | undefined;
  providers: Provider[];
  project?: AppProject;
  projectHref?: string;
}) {
  const sub = session.subagents.find((s) => s.call === call);
  const modelLabel = subagentModelLabel(session, sub?.model ?? "", agent, providers);
  const running = sub?.state === SubagentState.RUNNING;
  const ctx = useMemo(() => ({ client, session: session.id }), [client, session.id]);
  if (useMasking())
    return (
      <>
        <AgentAppHeader />
        <EmptyNote label="***" />
      </>
    );
  return (
    <>
      <AgentAppHeader
        title={<MaskedText value={sub ? subagentTitle(sub) : t("subagent.untitled")} />}
        {...(project ? { project, ...(projectHref ? { projectHref } : {}) } : {})}
      />
      <div className="relative flex min-h-0 flex-1 flex-col">
        <SubagentsContext value={ctx}>
          <MessageScrollerProvider autoScroll>
            <MessageScroller className="min-h-0 flex-1">
              <MessageScrollerViewport
                aria-label={t("session.conversation")}
                lang={contentLang}
                className="overflow-x-hidden"
              >
                <AgentAppColumn render={<MessageScrollerContent />} className="py-4">
                  <MessageScrollerItem>
                    <SubagentSteps
                      call={call}
                      running={running}
                      asked
                      steps={(entries, r) => parts(entries, r, false, noAsks)}
                    />
                  </MessageScrollerItem>
                </AgentAppColumn>
              </MessageScrollerViewport>
            </MessageScroller>
          </MessageScrollerProvider>
        </SubagentsContext>
        <AgentAppDock>
          <AgentAppColumn>
            {modelLabel && (
              <p className="truncate text-sm text-muted-foreground" title={modelLabel}>
                {modelLabel}
              </p>
            )}
            <p className="text-sm text-muted-foreground">
              {t("subagent.of")}{" "}
              <a className="text-foreground underline-offset-4 hover:underline" href={parentHref}>
                <MaskedText value={sessionTitle(session)} />
              </a>
              {" · "}
              {t("subagent.readOnly")}
            </p>
          </AgentAppColumn>
        </AgentAppDock>
      </div>
    </>
  );
}
