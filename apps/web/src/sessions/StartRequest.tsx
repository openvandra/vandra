import { Folder01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  AgentState,
  type AppCommands,
  type StartRequest as Asked,
  type Request,
  type StartChoice,
} from "@vandra/app";
import { useContext, useRef, useState } from "react";
import {
  AgentLaunch,
  AgentLaunchControls,
  AgentLaunchEdit,
  AgentLaunchList,
  AgentLaunchMessage,
  AgentLaunchMeta,
  AgentLaunchMetaItem,
  AgentLaunchTitle,
} from "@/components/agent-launch";
import {
  AgentRequest,
  AgentRequestContent,
  AgentRequestFooter,
  AgentRequestTitle,
} from "@/components/agent-request";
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
import { Input } from "@/components/ui/input";
import { InputGroup, InputGroupAddon, InputGroupTextarea } from "@/components/ui/input-group";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { t } from "../shared/messages.ts";
import { PrivateRequestError } from "../shared/PrivateError.tsx";
import { choiceLabel } from "./choiceLabel.ts";
import { ModelPicker } from "./ModelPicker.tsx";
import { levelName, PermissionPicker } from "./Permissions.tsx";
import { networkLimits } from "./planLimits.ts";
import { startIcon } from "./Requests.tsx";
import { fitChoice, sentPrompt } from "./startChoice.ts";
import { BridgeNodes } from "./useBridging.ts";

// StartRequests shows the sessions an agent asks to start, as the Node
// plans each, in one card: the user changes any of them, leaves some out,
// and starts the rest, starts them and later ones alike without asking,
// or starts none.
export function StartRequests({
  requests,
  commands,
}: {
  requests: Request[];
  commands: AppCommands;
}) {
  const asked = requests.flatMap((r) =>
    r.kind.case === "start" && r.kind.value.choice ? [{ id: r.id, start: r.kind.value }] : [],
  );
  const [changed, setChanged] = useState<Record<string, StartChoice>>({});
  const [left, setLeft] = useState<ReadonlySet<string>>(new Set());
  const [error, setError] = useState("");
  const sent = useRef(false);
  if (asked.length === 0) return null;
  const choiceOf = (a: (typeof asked)[number]) => changed[a.id] ?? a.start.choice!;
  const several = asked.length > 1;

  const answer = async (start: boolean, remember = false) => {
    if (sent.current) return;
    sent.current = true;
    setError("");
    for (const a of asked) {
      const choice = choiceOf(a);
      const out =
        start && !left.has(a.id)
          ? await commands.answerStart(
              a.id,
              { ...choice, prompt: sentPrompt(choice.prompt, a.start.prompt) },
              remember,
            )
          : await commands.answer(a.id, "cancel");
      if (!out.accepted) {
        sent.current = false;
        setError(t("command.rejected", { message: out.message }));
        return;
      }
    }
  };

  const launches = asked.map((a) => (
    <Launch
      key={a.id}
      asked={a.start}
      choice={choiceOf(a)}
      onChange={(choice) => setChanged((all) => ({ ...all, [a.id]: choice }))}
      {...(several
        ? {
            included: !left.has(a.id),
            onIncludedChange: (on: boolean) =>
              setLeft((all) => {
                const next = new Set(all);
                if (on) next.delete(a.id);
                else next.add(a.id);
                return next;
              }),
          }
        : {})}
    />
  ));
  return (
    <AgentRequest icon={startIcon}>
      <AgentRequestTitle>
        {several ? t("start.titleMany", { n: asked.length }) : t("start.title")}
      </AgentRequestTitle>
      <AgentRequestContent>
        {several ? <AgentLaunchList>{launches}</AgentLaunchList> : launches}
      </AgentRequestContent>
      {error && <PrivateRequestError>{error}</PrivateRequestError>}
      <AgentRequestFooter>
        <Button size="sm" variant="ghost" onClick={() => void answer(false)}>
          {t("start.cancel")}
        </Button>
        <Button size="sm" variant="outline" onClick={() => void answer(true, true)}>
          {t("start.always")}
        </Button>
        <Button size="sm" onClick={() => void answer(true)}>
          {several ? t("start.startMany") : t("start.start")}
        </Button>
      </AgentRequestFooter>
    </AgentRequest>
  );
}

// Launch is one session to start: at a glance what it is and runs with,
// every part of it to change once opened. A copy keeps its agent, machine
// and folder.
function Launch({
  asked,
  choice,
  onChange,
  included,
  onIncludedChange,
}: {
  asked: Asked;
  choice: StartChoice;
  onChange: (choice: StartChoice) => void;
  included?: boolean;
  onIncludedChange?: (included: boolean) => void;
}) {
  const { nodes, models } = useContext(BridgeNodes);
  const machines = nodes.filter((n) => n.entry.node !== undefined);
  const machine = machines.find((n) => n.entry.node === choice.node);
  const model = machine ? models.get(machine.entry.key) : undefined;
  const agents = model?.agents.filter((a) => !a.terminal && a.state !== AgentState.FAILED) ?? [];
  const providers = model?.providers ?? [];
  const agent = agents.find((a) => a.id === choice.agent);
  const change = (next: Partial<StartChoice>) => onChange({ ...choice, ...next });
  const prompt = choice.prompt || asked.prompt;
  const copy = asked.copy;
  return (
    <AgentLaunch
      {...(included !== undefined ? { included } : {})}
      {...(onIncludedChange ? { onIncludedChange } : {})}
      labels={{ edit: t("start.edit"), done: t("start.done"), include: t("start.start") }}
    >
      <AgentLaunchTitle
        editor={
          <Input
            aria-label={t("start.name")}
            value={choice.title}
            onChange={(e) => change({ title: e.target.value })}
          />
        }
      >
        {choice.title}
      </AgentLaunchTitle>
      <AgentLaunchMeta>
        {copy && <AgentLaunchMetaItem fixed>{t("start.copy")}</AgentLaunchMetaItem>}
        {copy && machines.length > 1 && (
          <AgentLaunchMetaItem fixed>
            {machine?.entry.name ?? choice.node.slice(0, 12)}
          </AgentLaunchMetaItem>
        )}
        {copy && <AgentLaunchMetaItem fixed>{choice.cwd}</AgentLaunchMetaItem>}
        <AgentLaunchMetaItem>
          {agent ? `${agent.name} · ${choiceLabel(agent, providers, choice)}` : choice.agent}
        </AgentLaunchMetaItem>
        {!copy && machines.length > 1 && (
          <AgentLaunchMetaItem>
            {machine?.entry.name ?? choice.node.slice(0, 12)}
          </AgentLaunchMetaItem>
        )}
        {!copy && <AgentLaunchMetaItem>{choice.cwd}</AgentLaunchMetaItem>}
        {agent && <AgentLaunchMetaItem>{levelName(agent, choice.permission)}</AgentLaunchMetaItem>}
      </AgentLaunchMeta>
      <AgentLaunchMessage>{prompt}</AgentLaunchMessage>
      <AgentLaunchEdit>
        <InputGroup>
          <InputGroupTextarea
            aria-label={t("start.prompt")}
            value={prompt}
            onChange={(e) => change({ prompt: e.target.value })}
          />
          <InputGroupAddon align="block-end">
            <AgentLaunchControls>
              <ModelPicker
                node={machine?.entry.key}
                agent={agent}
                agents={copy && agent ? [agent] : agents}
                providers={providers}
                {...(model && machine
                  ? {
                      limits: networkLimits(
                        model.limits,
                        [...models].flatMap(([k, m]) =>
                          k === machine.entry.key ? [] : [m.limits],
                        ),
                      ),
                    }
                  : {})}
                value={{ provider: choice.provider, model: choice.model, effort: choice.effort }}
                onAgentChange={(agentId) =>
                  onChange(
                    fitChoice(
                      { ...choice, agent: agentId, provider: "", model: "", effort: "" },
                      agents,
                      providers,
                    ),
                  )
                }
                onValueChange={(c, agentId) =>
                  onChange(
                    fitChoice(
                      {
                        ...choice,
                        agent: agentId,
                        provider: c.provider,
                        model: c.model,
                        effort: c.effort,
                      },
                      agents,
                      providers,
                    ),
                  )
                }
              />
              {!copy && machines.length > 1 && (
                <ComposerSelect
                  value={choice.node}
                  onValueChange={(node: string) => {
                    const to = machines.find((n) => n.entry.node === node);
                    const m = to ? models.get(to.entry.key) : undefined;
                    if (!m) return;
                    onChange(
                      fitChoice(
                        { ...choice, node },
                        m.agents.filter((a) => !a.terminal && a.state !== AgentState.FAILED),
                        m.providers,
                      ),
                    );
                  }}
                >
                  <ComposerSelectTrigger
                    aria-label={`${t("start.machine")}: ${machine?.entry.name ?? ""}`}
                  >
                    <ComposerSelectValue>
                      {machine?.entry.name ?? choice.node.slice(0, 12)}
                    </ComposerSelectValue>
                  </ComposerSelectTrigger>
                  <ComposerSelectContent title={t("start.machine")}>
                    <ComposerSelectList aria-label={t("start.machine")}>
                      {machines.map((n) => (
                        <ComposerSelectItem key={n.entry.key} value={n.entry.node!}>
                          {n.entry.name}
                        </ComposerSelectItem>
                      ))}
                    </ComposerSelectList>
                  </ComposerSelectContent>
                </ComposerSelect>
              )}
              {!copy && <FolderPicker cwd={choice.cwd} onChange={(cwd) => change({ cwd })} />}
              <PermissionPicker
                agent={agent}
                value={choice.permission}
                onValueChange={(permission) => change({ permission })}
              />
              <ComposerOptionButton
                aria-pressed={choice.child}
                onClick={() => change({ child: !choice.child })}
              >
                {t("start.child")}
              </ComposerOptionButton>
            </AgentLaunchControls>
          </InputGroupAddon>
        </InputGroup>
      </AgentLaunchEdit>
    </AgentLaunch>
  );
}

// FolderPicker changes the folder a session starts in, typed in a popover
// from its button along the box's foot.
function FolderPicker({ cwd, onChange }: { cwd: string; onChange: (cwd: string) => void }) {
  return (
    <Popover>
      <PopoverTrigger
        render={<ComposerOptionButton chevron aria-label={`${t("start.cwd")}: ${cwd}`} />}
      >
        <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />
        <span className="max-w-48 truncate">{cwd}</span>
      </PopoverTrigger>
      <PopoverContent align="start" sheetTitle={t("start.cwd")} className="w-96">
        <Input aria-label={t("start.cwd")} value={cwd} onChange={(e) => onChange(e.target.value)} />
      </PopoverContent>
    </Popover>
  );
}
