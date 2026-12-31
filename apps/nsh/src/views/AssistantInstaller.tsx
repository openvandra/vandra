import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { addAgent, newOperationId } from "@vandra/app";
import {
  Button,
  Input,
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
  Text,
} from "agentui/native";
import { effect, signal, View } from "nsh";
import {
  type AssistantData,
  type AssistantPreset,
  assistantRows,
  customAssistant,
  runAssistantAction,
  watchAssistants,
} from "../client/assistant-install.ts";
import { pt } from "./pluginMessages.ts";
import { sanitizePluginText } from "./pluginText.ts";

export function AssistantInstaller(props: { remote: Remote; machine: string }) {
  const open = signal(false);
  const data = signal<AssistantData | undefined>(undefined);
  const error = signal("");
  const pending = signal<{ agent: string; operationId?: string } | undefined>(undefined);
  const id = signal("");
  const path = signal("");
  const preset = signal<AssistantPreset>("custom");
  const selectPreset = (value: AssistantPreset) => {
    preset.set(value);
    id.set(value === "custom" ? "" : `agy-${value}`);
    path.set(value === "custom" ? "" : "vandra-agy-plugin");
  };
  let owner: { remote: Remote } | undefined;
  effect(() => {
    const remote = props.remote;
    const visible = open();
    data.set(undefined);
    error.set("");
    pending.set(undefined);
    selectPreset("custom");
    if (!visible || !remote) return;
    owner = { remote };
    const close = watchAssistants(remote, data.set, (cause) => error.set(cause.message));
    return () => {
      owner = undefined;
      close();
    };
  });
  // The command reply can arrive before the selected Node's mirrors catch up.
  effect(() => {
    const request = pending();
    const snapshot = data();
    if (!request || !snapshot) return;
    const observed = request.operationId
      ? snapshot.operations.some(
          (op) => op.id === request.operationId && op.agent === request.agent,
        )
      : snapshot.configs.some((config) => config.id === request.agent && !config.removed);
    if (observed) {
      if (!request.operationId && request.agent === id().trim()) {
        selectPreset("custom");
      }
      pending.set(undefined);
    }
  });
  const run = async (
    agent: string,
    execute: (remote: Remote, operationId: string) => Promise<CommandOutcome> | undefined,
    operationId?: string,
  ) => {
    const scope = owner;
    const remote = scope?.remote;
    if (!data() || !remote || remote !== props.remote || remote.state !== "connected" || pending())
      return;
    const request = { agent, operationId };
    pending.set(request);
    error.set("");
    try {
      const outcome = await execute(remote, operationId ?? "");
      if (owner !== scope || pending() !== request || outcome?.accepted) return;
      error.set(outcome?.message || outcome?.code || pt("plugins.verifyFailed"));
    } catch (cause) {
      if (owner !== scope || pending() !== request) return;
      error.set(String(cause));
    }
    pending.set(undefined);
  };
  const rows = () => (data() ? assistantRows(data()!) : []);
  const add = () => {
    const key = id().trim();
    const executable = path().trim();
    if (!key || !executable) return;
    if (data()?.configs.some((c) => c.id === key && !c.removed)) {
      error.set(pt("plugins.install.taken"));
      return;
    }
    const config = customAssistant(key, executable, preset());
    void run(key, (remote) => addAgent(remote, config));
  };
  return (
    <View class="gap-3">
      <Button class="self-start" variant="outline" onPress={() => open.set(!open())}>
        {open() ? pt("plugins.cancel") : pt("plugins.install.title")}
      </Button>
      <If when={open()}>
        <If when={error()}>
          <Text size="sm" tone="destructive">
            {sanitizePluginText(error(), 200)}
          </Text>
        </If>
        <If when={!error() && (!data() || !!pending())}>
          <Text size="sm">{pt("plugins.install.wait")}</Text>
        </If>
        <If when={data()}>
          <ItemGroup>
            <Each of={rows()} key={(row) => row.id}>
              {(row) => (
                <Item size="compact">
                  <ItemContent>
                    <ItemTitle text={sanitizePluginText(row().name, 80)} />
                    <ItemDescription>
                      {[
                        sanitizePluginText(row().version, 80),
                        row().config && !row().config?.enabled
                          ? pt("plugins.status.disabled")
                          : row().ready && pt("plugins.status.ready"),
                        row().status && pt(`plugins.install.${row().status!}`),
                        sanitizePluginText(row().problem, 120),
                      ]
                        .filter(Boolean)
                        .join(" · ") || pt("plugins.status.notInstalled")}
                    </ItemDescription>
                  </ItemContent>
                  <ItemActions>
                    <If when={row().action}>
                      <Button
                        variant="outline"
                        disabled={!!pending()}
                        onPress={() =>
                          void run(
                            row().id,
                            (remote, operationId) => runAssistantAction(remote, row(), operationId),
                            row().action === "add" ? undefined : newOperationId(),
                          )
                        }
                      >
                        {pt(`plugins.install.${row().action!}`)}
                      </Button>
                    </If>
                  </ItemActions>
                </Item>
              )}
            </Each>
          </ItemGroup>
          <View class="flex-row flex-wrap gap-2">
            <Each of={["custom", "herdr", "rex"] as const} key={(value) => value}>
              {(value) => (
                <Button
                  variant={preset() === value() ? "default" : "outline"}
                  disabled={!!pending()}
                  onPress={() => {
                    if (preset() !== value()) selectPreset(value());
                  }}
                >
                  {value() === "custom"
                    ? pt("plugins.install.custom")
                    : value() === "herdr"
                      ? "AGY (Herdr)"
                      : "AGY (Rex)"}
                </Button>
              )}
            </Each>
          </View>
          <Text size="sm">
            {preset() === "custom"
              ? pt("plugins.custom.hint")
              : pt("plugins.install.agy", {
                  machine: props.machine,
                  backend: preset() === "rex" ? "rex CLI + Rex Server" : "herdr-core",
                })}
          </Text>
          <Input
            placeholder={pt("plugins.install.id")}
            value={id()}
            disabled={!!pending()}
            onValueChange={(e) => id.set(e.value)}
          />
          <Input
            placeholder={pt("plugins.install.path", { machine: props.machine })}
            value={path()}
            disabled={!!pending()}
            onValueChange={(e) => path.set(e.value)}
          />
          <Button
            class="self-start"
            disabled={!!pending() || !/^[a-z][a-z0-9-]{0,31}$/.test(id().trim()) || !path().trim()}
            onPress={add}
          >
            {pt("plugins.install.add")}
          </Button>
        </If>
      </If>
    </View>
  );
}
