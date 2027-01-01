import type { Agent, ChildDefaults, ChildDefaultsInit, Provider } from "@vandra/app";
import {
  AgentAppPage,
  Button,
  Field,
  FieldError,
  FieldGroup,
  FieldLabel,
  Text,
} from "agentui/native";
import { signal, View } from "nsh";
import { agentDisplayName } from "../shared/vendor.ts";
import { AgentMark } from "./AgentMark.tsx";
import { draftSelectableAgents, effortOptions } from "./agentModels.ts";
import {
  childDefaultProviders,
  withAgentEffort,
  withAgentModel,
  withDefaultAgent,
  withoutAgentDefault,
} from "./childDefaults.ts";
import { FieldRow, FieldRowLabel } from "./FieldRow.tsx";
import { sharedText, t } from "./messages.ts";
import { VandraModelPicker } from "./VandraModelPicker.tsx";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export function ChildDefaultsPage(props: {
  held?: ChildDefaults;
  network?: ChildDefaults;
  project?: boolean;
  agents: Agent[];
  providers: Provider[];
  onChange: (next: ChildDefaultsInit) => Promise<void>;
}) {
  const busy = signal(false);
  const error = signal("");
  const allowedAgents = () => draftSelectableAgents(props.agents);
  const allowedProviders = () => childDefaultProviders(props.providers);
  const save = (next: ChildDefaultsInit) => {
    if (busy()) return;
    busy.set(true);
    error.set("");
    void props
      .onChange(next)
      .catch((err) => error.set(err instanceof Error ? err.message : String(err)))
      .finally(() => busy.set(false));
  };
  return (
    <AgentAppPage
      title={props.project ? t("childDefaults.title") : sharedText("settings.agentSessionDefaults")}
    >
      <FieldGroup>
        <Field orientation="responsive">
          <FieldLabel text={t("childDefaults.agent")} />
          <FieldRow>
            <View class="min-w-0 flex-1">
              <WorkspaceChoice
                testID="defaults-agent"
                field
                class="w-full"
                title={t("childDefaults.agent")}
                value={
                  props.held?.agent || (props.project && props.network?.agent)
                    ? `agent:${props.held?.agent || props.network?.agent}`
                    : "same"
                }
                disabled={busy()}
                items={[
                  { value: "same", label: t("childDefaults.sameAgent") },
                  ...allowedAgents().map((agent) => ({
                    value: `agent:${agent.id}`,
                    label: agentDisplayName(agent),
                  })),
                ]}
                onValueChange={(value) =>
                  save(withDefaultAgent(props.held, value === "same" ? "" : value.slice(6)))
                }
              />
            </View>
            <If when={props.project && !props.held?.agent}>
              <Text size="xs" tone="muted">
                {t("childDefaults.network")}
              </Text>
            </If>
            <If when={props.project && props.held?.agent}>
              <Button
                variant="ghost"
                size="sm"
                onPress={() => save(withDefaultAgent(props.held, ""))}
              >
                {t("childDefaults.reset")}
              </Button>
            </If>
          </FieldRow>
        </Field>
        <Text size="xs" tone="muted">
          {t("childDefaults.modelAndEffort")}
        </Text>
        <Each of={allowedAgents()} key={(agent) => agent.id}>
          {(agent) => {
            const row = () => props.held?.agents.find((item) => item.agent === agent().id);
            const inherited = () =>
              props.project
                ? props.network?.agents.find((item) => item.agent === agent().id)
                : undefined;
            const current = () => row()?.model ?? inherited()?.model;
            const effort = () => row()?.effort || inherited()?.effort || "";
            const allEfforts = () => {
              const chosen = current();
              const own = chosen
                ? effortOptions(agent(), allowedProviders(), chosen, t("model.default"))
                : [];
              const options = own.length
                ? own
                : agent().models.flatMap((model) =>
                    model.efforts.map((effort) => ({
                      value: effort.id,
                      label: effort.name || effort.id,
                    })),
                  );
              return [...new Map(options.map((option) => [option.value, option])).values()];
            };
            return (
              <Field orientation="responsive">
                <FieldRowLabel>
                  <AgentMark id={agent().id} />
                  <FieldLabel text={agentDisplayName(agent())} />
                </FieldRowLabel>
                <FieldRow>
                  <View class="min-w-0 flex-1">
                    <VandraModelPicker
                      field
                      agent={agent()}
                      providers={allowedProviders()}
                      value={{
                        provider: current()?.provider ?? "",
                        model: current()?.model ?? "",
                        effort: row()?.effort ?? "",
                      }}
                      disabled={busy()}
                      unset={{ label: t("childDefaults.auto") }}
                      unsetChosen={!current()}
                      onUnsetSelect={() => save(withAgentModel(props.held, agent().id, undefined))}
                      onValueChange={(choice) =>
                        save(withAgentModel(props.held, agent().id, choice))
                      }
                    />
                  </View>
                  <If when={allEfforts().length > 0}>
                    <WorkspaceChoice
                      field
                      class="shrink-0"
                      title={t("childDefaults.effort")}
                      value={effort() ? `effort:${effort()}` : "default"}
                      disabled={busy()}
                      items={[
                        { value: "default", label: t("childDefaults.auto") },
                        ...allEfforts().map((option) => ({
                          ...option,
                          value: `effort:${option.value}`,
                        })),
                      ]}
                      onValueChange={(value) =>
                        save(
                          withAgentEffort(
                            props.held,
                            agent().id,
                            value === "default" ? "" : value.slice(7),
                          ),
                        )
                      }
                    />
                  </If>
                  <If when={props.project && !row()?.model && !row()?.effort}>
                    <Text size="xs" tone="muted">
                      {t("childDefaults.network")}
                    </Text>
                  </If>
                  <If when={props.project && (row()?.model || row()?.effort)}>
                    <Button
                      variant="ghost"
                      size="sm"
                      onPress={() => save(withoutAgentDefault(props.held, agent().id))}
                    >
                      {t("childDefaults.reset")}
                    </Button>
                  </If>
                </FieldRow>
              </Field>
            );
          }}
        </Each>
        <If when={error()}>
          <FieldError>{error()}</FieldError>
        </If>
      </FieldGroup>
    </AgentAppPage>
  );
}
