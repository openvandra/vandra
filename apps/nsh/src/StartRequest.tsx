import {
  type Agent,
  PermissionRisk,
  type Project,
  type Provider,
  type Request,
  type StartChoice,
} from "@vandra/app";
import {
  AgentLaunch,
  AgentRequest,
  AgentRequestError,
  Field,
  FieldLabel,
  Input,
  Switch,
  Text,
  Textarea,
} from "agentui/native";
import { signal, View } from "nsh";
import { AgentModelPicker } from "./views/AgentModelPicker.tsx";
import { draftSelectableAgents } from "./views/agentModels.ts";
import { WorkspaceChoice } from "./views/WorkspaceChoice.tsx";

export function StartRequest(props: {
  request: Request;
  connected: boolean;
  pending: boolean;
  accepted: boolean;
  uncertain: boolean;
  error: string;
  nodeName: string;
  nodeId: string;
  agents: Agent[];
  providers: Provider[];
  projects: Project[];
  onAnswer: (choice: StartChoice | null) => void;
}) {
  const asked = () => (props.request.kind.case === "start" ? props.request.kind.value : undefined);
  const choice = signal(asked()?.choice);
  const local = () => choice()?.node === props.nodeId;
  const agent = () => props.agents.find((a) => a.id === choice()?.agent);
  const change = (next: Partial<StartChoice>) => {
    const held = choice();
    if (held) choice.set({ ...held, ...next });
  };
  const title = signal(asked()?.choice?.title ?? "");
  const prompt = signal(asked()?.prompt ?? "");
  const disabled = () =>
    !props.connected ||
    props.pending ||
    props.accepted ||
    props.uncertain ||
    !!props.request.answer;
  return (
    <AgentRequest
      testID="start-request"
      title="Start a conversation?"
      decision={props.request.answer ? { summary: "The Node recorded your answer." } : undefined}
      waiting={props.accepted ? { summary: "Waiting for the Node’s recorded answer." } : undefined}
      onAction={({ index }) => {
        if (disabled()) return;
        if (index === 0) return props.onAnswer(null);
        const held = choice();
        if (held && index === 1) props.onAnswer({ ...held, title: title(), prompt: prompt() });
      }}
      actions={[
        {
          label: "Cancel",
          testID: "start-cancel",
          variant: "outline",
          disabled: disabled(),
        },
        {
          label: "Start",
          testID: "start-approve",
          disabled: disabled() || !asked()?.choice,
        },
      ]}
    >
      <If when={asked()?.choice} else={<Text tone="muted">Waiting for the Node’s proposal.</Text>}>
        <AgentLaunch
          title={title() || "New conversation"}
          message={prompt()}
          editable={!disabled()}
          meta={[
            { label: props.nodeName },
            { label: choice()?.agent ?? "" },
            {
              label:
                props.providers.find((p) => p.id === choice()?.provider)?.name ||
                choice()?.provider ||
                "Agent sign-in",
            },
            { label: choice()?.model || "Default model" },
            { label: choice()?.permission || "Default permissions" },
            { label: choice()?.cwd || "Scratch directory" },
            {
              label: asked()?.copy
                ? "Continue existing session"
                : choice()?.child
                  ? "Child conversation"
                  : "Independent conversation",
            },
          ]}
          titleEditor={
            <Input
              testID="start-title"
              value={title()}
              onValueChange={(event) => title.set(event.value)}
              disabled={disabled()}
            />
          }
        >
          <View class="gap-2">
            <Field>
              <FieldLabel text="First message" />
              <Textarea
                testID="start-prompt"
                value={prompt()}
                onChange={(event) => prompt.set(event.value)}
                disabled={disabled()}
              />
            </Field>
          </View>
        </AgentLaunch>
        <If when={local() && choice()}>
          <AgentModelPicker
            agents={
              asked()?.copy
                ? props.agents.filter((a) => a.id === asked()?.choice?.agent)
                : draftSelectableAgents(props.agents)
            }
            providers={props.providers}
            nodeName={props.nodeName}
            agent={choice()!.agent}
            choice={{
              provider: choice()!.provider,
              model: choice()!.model,
              effort: choice()!.effort,
            }}
            disabled={disabled()}
            onAgentChange={(id) =>
              change({
                agent: id,
                provider: "",
                model: "",
                effort: "",
                permission: props.agents.find((a) => a.id === id)?.permissions[0]?.id ?? "",
              })
            }
            onChoiceChange={change}
          />
          <WorkspaceChoice
            testID="start-permission"
            title="Permissions"
            value={choice()!.permission || agent()?.permissions[0]?.id}
            disabled={disabled()}
            items={
              agent()?.permissions.map((p) => ({
                value: p.id,
                label: p.label || p.id,
                description: p.description,
                tone: p.risk === PermissionRisk.FULL ? ("destructive" as const) : undefined,
              })) ?? []
            }
            onValueChange={(permission) => change({ permission })}
          />
          <If when={!asked()?.copy}>
            <WorkspaceChoice
              title="Project"
              value={choice()!.cwd}
              disabled={disabled()}
              items={[
                { value: "", label: "Scratch directory" },
                ...Array.from(
                  new Set(
                    [
                      ...props.projects.filter((p) => !p.hidden).map((p) => p.path),
                      choice()!.cwd,
                    ].filter(Boolean),
                  ),
                ).map((path) => ({ value: path, label: path })),
              ]}
              onValueChange={(cwd) => change({ cwd })}
            />
          </If>
          <Field orientation="horizontal">
            <FieldLabel text="Child conversation" />
            <Switch
              checked={choice()!.child}
              disabled={disabled()}
              onCheckedChange={(event) => change({ child: event.checked })}
            />
          </Field>
        </If>
        <Text size="sm" tone="muted">
          Permissions: {choice()?.permission || "Default"}
        </Text>
        <Text size="sm" tone="muted">
          Directory: {choice()?.cwd || "Scratch directory"}
        </Text>
      </If>
      <If when={props.error}>
        <AgentRequestError>{props.error}</AgentRequestError>
      </If>
    </AgentRequest>
  );
}
