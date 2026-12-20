import { type Agent, type Provider, type Session, SubagentState } from "@vandra/app";
import type { AppConversation } from "@/components/agent-app/agent-app-sidebar";
import { t } from "../shared/messages.ts";
import { mapTree } from "./conversationTree.ts";

// A subagent's row in the sidebar is named after its conversation's:
// "<conversation>/a/<call>". A conversation's own id never has a "/".
const mark = "/a/";

export const subagentRowId = (conversation: string, call: string) =>
  `${conversation}${mark}${call}`;

// subagentOfRow is the conversation and call a row's id names, if it is a
// subagent's.
export function subagentOfRow(id: string): { conversation: string; call: string } | undefined {
  const at = id.indexOf(mark);
  return at < 0 ? undefined : { conversation: id.slice(0, at), call: id.slice(at + mark.length) };
}

export const subagentTitle = (s: { title: string }) => s.title || t("subagent.untitled");

// subagentRows are the rows of session s's subagents, as the Node lists
// them, under its row id; newest first, the running marked so.
export function subagentRows(
  s: Pick<Session, "subagents">,
  id: string,
  icon?: AppConversation["icon"],
): AppConversation[] {
  return s.subagents.toReversed().map((sub) => ({
    id: subagentRowId(id, sub.call),
    title: subagentTitle(sub),
    ...(icon ? { icon } : {}),
    ...(sub.state === SubagentState.RUNNING ? { status: "running" as const } : {}),
  }));
}

// withSubagents adds under each row, at any depth, the rows of its
// subagents, among the conversations it started, the latest first by
// started.
export function withSubagents(
  rows: AppConversation[],
  subagentsOf: (id: string) => AppConversation[],
  started: (id: string) => number,
): AppConversation[] {
  return mapTree(rows, (r, nested) => {
    const children = [...nested, ...subagentsOf(r.id)].sort(
      (a, b) => started(b.id) - started(a.id),
    );
    return children.length ? { ...r, children } : r;
  });
}

// A child uses its session's provider, but only its own recorded model.
export function subagentModelLabel(
  session: Pick<Session, "provider" | "agent">,
  model: string,
  agent: Pick<Agent, "id" | "name"> | undefined,
  providers: Pick<Provider, "id" | "name">[],
): string {
  if (!model) return "";
  const source = session.provider
    ? providers.find((p) => p.id === session.provider)?.name || t("model.unknownProvider")
    : t("model.own", { agent: agent?.name || session.agent });
  return [source, model].join(" · ");
}
