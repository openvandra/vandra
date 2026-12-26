import {
  CheckListIcon,
  Folder01Icon,
  GitBranchIcon,
  GitBranchPlusIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import {
  type Agent,
  type AppCommands,
  addWorktree,
  antigravityChosen,
  type Provider,
  saveAntigravity,
} from "@vandra/app";
import { type ReactNode, useContext, useEffect, useMemo, useState } from "react";
import { AgentAppDock, AgentAppHeader, AgentAppStart } from "@/components/agent-app/agent-app";
import { ComposerPinned } from "@/components/composer";
import {
  ComposerOptionButton,
  ComposerSelect,
  ComposerSelectContent,
  ComposerSelectItem,
  ComposerSelectList,
  ComposerSelectTrigger,
  ComposerSelectValue,
} from "@/components/composer-select";
import { Button } from "@/components/ui/button";
import { FieldDescription } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import type { NodeEntry } from "../node/nodes.ts";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { PrivateError } from "../shared/PrivateError.tsx";
import { draftAccountIssue, draftReason } from "./draftChoices.ts";
import { FlowDialog } from "./FlowDialog.tsx";
import { inNewWorktree, lastChoices } from "./lastChoices.ts";
import { ModelPicker } from "./ModelPicker.tsx";
import { NewConversationComposer } from "./NewConversationComposer.tsx";
import { networkAntigravity } from "./nodeModels.ts";
import { PermissionPicker } from "./Permissions.tsx";
import { ProjectDialog } from "./ProjectDialog.tsx";
import type { PlanLimits } from "./planLimits.ts";
import { rememberedProject } from "./projectPreference.ts";
import type { ProjectRow } from "./projectsList.ts";
import { navigate } from "./route.ts";
import { BridgeNodes } from "./useBridging.ts";
import { useDraftChoices } from "./useDraftChoices.ts";
import { useWorktrees } from "./useWorktrees.ts";
import { worktreeName } from "./worktreeName.ts";

export function NewConversation({
  client,
  commands,
  agents: offeredAgents,
  terminals: offeredTerminals,
  providers,
  limits,
  synced,
  project,
  node,
  nodeKey,
  nodes,
  rows,
  onPlacePick,
  onOpenPath,
  onStarted,
  chosen,
  header,
  children,
}: {
  // chosen is what the page around it already chose: a machine's page its
  // machine and no project, as its projects are opened from the page; a
  // project's its machine and project. Only the rest is chosen here.
  chosen?: "machine" | "project";
  // header and children are the page over the composer; without them, a
  // new conversation's.
  header?: ReactNode;
  children?: ReactNode;
  node?: string;
  nodeKey: string;
  nodes: NodeEntry[];
  rows: ProjectRow[];
  onPlacePick: (node: string, project: string | null) => void;
  onOpenPath: (path: string) => Promise<CommandOutcome>;
  onStarted?: (project: string | null, id: string) => void;
  client: Remote;
  commands: AppCommands;
  agents: Agent[];
  terminals: Agent[];
  providers: Provider[];
  limits: PlanLimits;
  synced: boolean;
  project: string | null;
}) {
  const agents = offeredAgents.filter((a) => !a.newWorkDisabled);
  const terminals = offeredTerminals.filter((a) => !a.newWorkDisabled);
  const [flowOpen, setFlowOpen] = useState(false);
  const [dialog, setDialog] = useState(false);
  const { models } = useContext(BridgeNodes);
  const model = models.get(nodeKey);
  const sessions = model?.sessions;
  const used = useMemo(
    () =>
      lastChoices(
        sessions ?? [],
        project,
        [...models].flatMap(([key, other]) => (key === nodeKey ? [] : other.sessions)),
      ),
    [models, nodeKey, sessions, project],
  );
  const latest = useMemo(
    () => (sessions ?? []).reduce((ms, s) => Math.max(ms, Number(s.createdMs)), 0),
    [sessions],
  );
  const draftAgents = [...agents, ...terminals];
  const { choices, choose, chooseAll } = useDraftChoices(
    nodeKey,
    draftAgents,
    providers,
    used,
    latest,
    project === null,
  );
  const worktrees = useWorktrees(client, project);
  // Where a draft works: in the project's own checkout, or in a new
  // worktree, on a branch named (by the Node when left empty) from a branch.
  const [place, setPlace] = useState<{
    client: Remote;
    project: string | null;
    fresh?: boolean;
    name: string;
    from?: string;
  }>({ client, project, name: "" });
  const current = place.client === client && place.project === project;
  const own = worktrees.checkouts.find((c) => c.path === project) ?? worktrees.checkouts[0];
  const creating =
    !!own &&
    (current && place.fresh !== undefined ? place.fresh : inNewWorktree(sessions ?? [], project));
  const branch = current ? place.name : "";
  const bases = useMemo(
    () =>
      [worktrees.main, ...worktrees.checkouts.map((c) => c.branch), ...worktrees.branches].filter(
        (b, i, all) => b && all.indexOf(b) === i,
      ),
    [worktrees.main, worktrees.checkouts, worktrees.branches],
  );
  const from = (current && place.from) || worktrees.main || own?.branch || "";
  const cwd = project === null ? null : creating ? project : (own?.path ?? project);
  const worktree = creating ? { branch, start: from ? { from } : {} } : undefined;
  const placeholder = worktreeName(new Date(), new Set(bases));
  const placeName = creating ? branch || placeholder : own?.branch || t("draft.detached");
  const agent = draftAgents.find((a) => a.id === choices.agent);
  const offline = nodes.find((n) => n.key === nodeKey)?.state !== "connected";
  const unavailable = draftReason({
    synced,
    offline,
    hasAgent: !!agent,
    ownOff: agent?.ownOff === true && choices.provider === "",
    accountIssue: draftAccountIssue(agent, providers, choices.provider),
    creating,
    branch,
    needsProject: agent?.terminal === true && project === null,
  });
  const reason = unavailable ? t(unavailable) : "";
  useEffect(() => {
    if (chosen) return;
    const handle = (event: KeyboardEvent) => {
      if (event.isComposing || event.defaultPrevented) return;
      if (event.key.toLowerCase() === "k" && (event.metaKey || event.ctrlKey)) {
        event.preventDefault();
        setDialog(true);
      }
    };
    window.addEventListener("keydown", handle, true);
    return () => window.removeEventListener("keydown", handle, true);
  }, [chosen]);
  const here = nodes.find((n) => n.key === nodeKey);
  const projectName =
    project === null
      ? t("draft.none")
      : (rows.find((r) => r.node.key === nodeKey && r.path === project)?.name ??
        project.split(/[\\/]/).filter(Boolean).at(-1) ??
        project);
  const prepareCwd = async (reset = true) => {
    if (!worktree || !cwd) return cwd ?? "";
    const checkout = await addWorktree(client, cwd, worktree.branch, worktree.start);
    if (reset) setPlace({ ...place, name: "" });
    worktrees.retry();
    return checkout.path;
  };
  const tools = (
    <>
      {!chosen && nodes.length > 1 && (
        <ComposerSelect
          value={nodeKey}
          onValueChange={(key) =>
            onPlacePick(key, project === null ? null : rememberedProject(rows, key))
          }
        >
          <ComposerSelectTrigger
            data-slot="new-conversation-machine"
            aria-label={`${t("draft.machine")}: ${here?.name ?? ""}`}
          >
            <NodeIcon os={here?.os} />
            <ComposerSelectValue>{here?.name}</ComposerSelectValue>
          </ComposerSelectTrigger>
          <ComposerSelectContent title={t("draft.machine")}>
            <ComposerSelectList aria-label={t("draft.machine")}>
              {nodes.map((n) => (
                <ComposerSelectItem
                  key={n.key}
                  value={n.key}
                  disabled={n.state !== "connected"}
                  {...(n.state !== "connected" ? { detail: t("draft.offline") } : {})}
                >
                  {n.name}
                </ComposerSelectItem>
              ))}
            </ComposerSelectList>
          </ComposerSelectContent>
        </ComposerSelect>
      )}
      {!chosen && (
        <ComposerOptionButton
          data-slot="new-conversation-project"
          chevron
          aria-label={`${t("draft.project")}: ${projectName}`}
          onClick={() => setDialog(true)}
        >
          <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />
          <span data-slot="draft-value" className="min-w-0 truncate">
            {projectName}
          </span>
        </ComposerOptionButton>
      )}
      {!!own && (
        <Popover>
          <PopoverTrigger
            render={<ComposerOptionButton chevron />}
            data-slot="new-conversation-place"
            aria-label={`${t("draft.checkout")}: ${placeName}`}
          >
            <HugeiconsIcon icon={creating ? GitBranchPlusIcon : GitBranchIcon} strokeWidth={2} />
            <span data-slot="draft-value" className="min-w-0 truncate">
              {placeName}
            </span>
          </PopoverTrigger>
          <PopoverContent align="start" sheetTitle={t("draft.checkout")} className="w-96">
            <ToggleGroup
              size="sm"
              variant="outline"
              spacing={0}
              className="w-full"
              value={[creating ? "new" : "own"]}
              onValueChange={(v: string[]) => {
                if (v[0]) setPlace({ ...place, client, project, fresh: v[0] === "new" });
              }}
            >
              <ToggleGroupItem value="own" className="min-w-0 flex-1">
                <HugeiconsIcon icon={GitBranchIcon} strokeWidth={2} />
                <span className="truncate">{own.branch || t("draft.detached")}</span>
              </ToggleGroupItem>
              <ToggleGroupItem value="new" className="shrink-0">
                <HugeiconsIcon icon={GitBranchPlusIcon} strokeWidth={2} />
                {t("draft.newWorktree")}
              </ToggleGroupItem>
            </ToggleGroup>
            {creating ? (
              <>
                <Input
                  data-slot="new-conversation-worktree-name"
                  aria-label={t("draft.branchName")}
                  placeholder={placeholder}
                  value={branch}
                  aria-invalid={/\s/.test(branch)}
                  size="sm"
                  onChange={(event) =>
                    setPlace({
                      ...place,
                      client,
                      project,
                      fresh: true,
                      name: event.target.value,
                    })
                  }
                />
                {from && (
                  <ComposerSelect
                    value={from}
                    onValueChange={(b) =>
                      setPlace({ ...place, client, project, fresh: true, from: b })
                    }
                  >
                    <ComposerSelectTrigger
                      data-slot="new-conversation-from"
                      aria-label={`${t("draft.from")}: ${from}`}
                      className="self-start"
                    >
                      <span className="text-muted-foreground">{t("draft.from")}</span>
                      <ComposerSelectValue>{from}</ComposerSelectValue>
                    </ComposerSelectTrigger>
                    <ComposerSelectContent title={t("draft.from")}>
                      <ComposerSelectList
                        aria-label={t("draft.from")}
                        labels={{ search: t("draft.findBranch"), empty: t("draft.noBranch") }}
                      >
                        {bases.map((b) => (
                          <ComposerSelectItem key={b} value={b}>
                            {b}
                          </ComposerSelectItem>
                        ))}
                      </ComposerSelectList>
                    </ComposerSelectContent>
                  </ComposerSelect>
                )}
              </>
            ) : (
              <span className="flex min-w-0 items-center gap-1 px-1 text-2sm text-muted-foreground">
                <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} className="size-3.5" />
                <span className="truncate">{own.path}</span>
              </span>
            )}
          </PopoverContent>
        </Popover>
      )}
      {synced && agent && (
        <>
          <ComposerPinned>
            <ModelPicker
              node={nodeKey}
              agent={agent}
              agents={draftAgents}
              providers={providers}
              limits={limits}
              value={{ provider: choices.provider, model: choices.model, effort: choices.effort }}
              onAgentChange={(id) => choose("agent", id)}
              onValueChange={(c, id) =>
                chooseAll([
                  ...(id === agent.id ? [] : [["agent", id] as const]),
                  ["provider", c.provider],
                  ["model", c.model],
                  ["effort", c.effort],
                ])
              }
            />
          </ComposerPinned>
          {!agent.terminal && (
            <ComposerOptionButton onClick={() => setFlowOpen(true)}>
              <HugeiconsIcon icon={CheckListIcon} strokeWidth={2} />
              {t("flow.title")}
            </ComposerOptionButton>
          )}
          {!agent.terminal && agent.permissions.length > 0 && (
            <PermissionPicker
              agent={agent}
              value={choices.permission}
              onValueChange={(level) => choose("permission", level)}
            />
          )}
        </>
      )}
    </>
  );
  // Antigravity runs over ACP until someone in the Network chooses; its
  // first drafts say so, for whoever would rather have its terminal.
  const askAntigravity =
    agent?.id === "agy-acp" && !antigravityChosen(networkAntigravity(models.values()));
  // Why the checkouts are not all there stays over the box, not in it.
  const notes = (worktrees.error || worktrees.partial || askAntigravity) && (
    <div className="flex flex-col gap-1 px-2">
      {askAntigravity && (
        <FieldDescription>
          {t("draft.antigravityAcp")}
          <Button
            variant="ghost"
            size="sm"
            onClick={() => {
              // A pick of it follows it into the other mode.
              choose("agent", agent.id);
              void saveAntigravity(client, false);
            }}
          >
            {t("draft.antigravityTerminal")}
          </Button>
          <Button variant="ghost" size="sm" onClick={() => void saveAntigravity(client, true)}>
            {t("draft.antigravityKeep")}
          </Button>
        </FieldDescription>
      )}
      {worktrees.error && (
        <PrivateError>
          {worktrees.error}
          <Button variant="ghost" size="sm" onClick={worktrees.retry}>
            {t("draft.retry")}
          </Button>
        </PrivateError>
      )}
      {worktrees.partial && <FieldDescription>{t("draft.checkoutsPartial")}</FieldDescription>}
    </div>
  );
  const composer = (
    <NewConversationComposer
      synced={synced}
      above={notes}
      tools={tools}
      nodeKey={nodeKey}
      client={client}
      commands={commands}
      agent={agent}
      choices={choices}
      cwd={cwd}
      project={project}
      prepareCwd={prepareCwd}
      reason={reason}
      {...(node ? { node } : {})}
      {...(onStarted ? { onStarted } : {})}
    />
  );
  return (
    <>
      {header ?? <AgentAppHeader title={t("draft.title")} />}
      {children ? (
        <>
          {children}
          <AgentAppDock>{composer}</AgentAppDock>
        </>
      ) : (
        <AgentAppStart title={t("draft.heading")}>{composer}</AgentAppStart>
      )}
      {flowOpen && agent && !agent.terminal && (
        <FlowDialog
          key={`flow:${nodeKey}`}
          client={client}
          sessions={sessions ?? []}
          openRun={(id) => {
            setFlowOpen(false);
            navigate({ kind: "conversation", id, ...(node ? { node } : {}) });
          }}
          target={[
            here?.name,
            projectName,
            agent.name || agent.id,
            choices.model,
            choices.permission,
          ]
            .filter(Boolean)
            .join(" · ")}
          reason={reason}
          close={() => setFlowOpen(false)}
          start={async (run, prompts, pauseBefore) => {
            const { id } = run;
            const result = await run.start(
              commands,
              () => prepareCwd(false),
              choices,
              prompts,
              pauseBefore,
            );
            if (result.accepted) {
              if (worktree) setPlace({ ...place, name: "" });
              onStarted?.(project, id);
              navigate({ kind: "conversation", id, ...(node ? { node } : {}) });
            }
            return result;
          }}
        />
      )}
      <ProjectDialog
        key={`project:${nodeKey}`}
        client={client}
        rows={rows}
        nodeKey={nodeKey}
        project={project}
        open={dialog}
        onOpenChange={setDialog}
        onPick={(path) => onPlacePick(nodeKey, path)}
        onNone={() => onPlacePick(nodeKey, null)}
        onOpenPath={onOpenPath}
      />
    </>
  );
}
