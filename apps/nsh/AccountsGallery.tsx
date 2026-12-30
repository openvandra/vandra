import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  AgentState,
  LimitKind,
  LimitStatus,
  ProviderCatalogSchema,
  ProviderKind,
  ProviderLimitsSchema,
  ProviderModelListSchema,
  ProviderResolutionSchema,
  ProviderSchema,
} from "@vandra/app";
import { AgentAppPage, Button } from "agentui/native";
import { mount, Storage, setColorScheme, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { AgentModelPicker } from "./src/views/AgentModelPicker.tsx";
import type { ModelSelection } from "./src/views/agentModels.ts";
import { ProviderEditor } from "./src/views/ProviderEditor.tsx";
import { ProvidersPage } from "./src/views/ProvidersPage.tsx";
import { UsagePage } from "./src/views/UsagePage.tsx";
import { VandraModelPicker } from "./src/views/VandraModelPicker.tsx";

const sampleNow = Date.now();
const sampleObserved = sampleNow - 2 * 60_000;

const agyAgent = create(AgentSchema, {
  id: "agy-acp",
  name: "Antigravity",
  agentAccounts: true,
  state: AgentState.READY,
  account: { label: "Google AI Ultra", email: "default@example.invalid" },
  models: [
    { id: "", name: "Default", standsFor: "Gemini 2.5 Pro" },
    { id: "default-pro", name: "Default Pro" },
  ],
});

const agyCliDisabled = create(AgentSchema, {
  id: "agy",
  name: "Antigravity CLI",
  newWorkDisabled: true,
  state: AgentState.READY,
  models: [{ id: "legacy", name: "Legacy" }],
});

const claudeAgent = create(AgentSchema, {
  id: "claude",
  name: "Claude Code",
  providerDialects: ["anthropic.messages"],
  state: AgentState.READY,
  models: [{ id: "sonnet", name: "Sonnet" }],
});

const codexAgent = create(AgentSchema, {
  id: "codex",
  name: "Codex",
  providerDialects: ["openai.responses"],
  state: AgentState.READY,
  models: [{ id: "codex-1", name: "Codex 1" }],
});

const readyAccount = create(ProviderSchema, {
  id: "acct-work",
  name: "Work",
  kind: ProviderKind.AGENT_ACCOUNT,
  local: true,
  agent: "agy-acp",
  state: AgentState.READY,
  account: { label: "Google AI Ultra", email: "work@example.invalid" },
  accountModels: [
    { id: "acct-pro", name: "Gemini 2.5 Pro" },
    { id: "acct-flash", name: "Gemini 2.5 Flash" },
  ],
});

const signedOutAccount = create(ProviderSchema, {
  id: "acct-out",
  name: "Expired",
  kind: ProviderKind.AGENT_ACCOUNT,
  local: true,
  agent: "agy-acp",
  state: AgentState.SIGNED_OUT,
});

const sharedLimits = new Map([
  [
    "home:agy-acp",
    create(ProviderLimitsSchema, {
      provider: "home:agy-acp",
      windows: [
        {
          id: "week",
          kind: LimitKind.WEEK,
          label: "Weekly window",
          usedFraction: 0.96,
          status: LimitStatus.WARNING,
          observedAtMs: BigInt(sampleObserved),
        },
      ],
    }),
  ],
  [
    "acct-work",
    create(ProviderLimitsSchema, {
      provider: "acct-work",
      windows: [
        {
          id: "5h",
          kind: LimitKind.FIVE_HOUR,
          label: "5-hour window",
          usedFraction: 0.64,
          status: LimitStatus.OK,
          observedAtMs: BigInt(sampleObserved),
        },
      ],
    }),
  ],
]);

const dualExitProviders = [
  create(ProviderSchema, {
    id: "exit-claude-a",
    name: "Studio Mac mini · Claude Code · Own",
    kind: ProviderKind.BRIDGE,
    node: "host-a",
    engine: "claude",
    exitId: "exit-a1",
    dialects: ["anthropic.messages"],
    models: { "anthropic.messages": { ids: ["sonnet"] } },
  }),
  create(ProviderSchema, {
    id: "exit-codex-a",
    name: "Studio Mac mini · Codex · Own",
    kind: ProviderKind.BRIDGE,
    node: "host-a",
    engine: "codex",
    exitId: "exit-a2",
    dialects: ["openai.responses"],
    models: { "openai.responses": { ids: ["codex-1"] } },
  }),
  create(ProviderSchema, {
    id: "exit-claude-b",
    name: "Studio Mac mini · Claude Code · Own",
    kind: ProviderKind.BRIDGE,
    node: "host-b",
    engine: "claude",
    exitId: "exit-b1",
    dialects: ["anthropic.messages"],
    models: { "anthropic.messages": { ids: ["sonnet"] } },
  }),
];

mount(() => {
  setColorScheme("light");
  const page = signal("accounts-new-wide");
  const compact = signal(false);
  const accountAgent = signal("agy-acp");
  const accountChoice = signal<ModelSelection>({ provider: "", model: "", effort: "" });
  const lockedChoice = signal<ModelSelection>({
    provider: "acct-work",
    model: "acct-pro",
    effort: "",
  });
  const singleChoice = signal<ModelSelection>({ provider: "", model: "", effort: "" });
  const dualExitAgent = signal("claude");
  const dualExitChoice = signal<ModelSelection>({ provider: "", model: "sonnet", effort: "" });
  void Storage.setItem("accounts-ready", "true");

  return (
    <Window id="accounts" title="Accounts gallery" defaultSize={{ width: 960, height: 760 }}>
      <View class="flex-1 bg-background" style={{ width: compact() ? 390 : undefined }}>
        <View class="flex-row flex-wrap gap-2 p-2">
          <Button
            testID="gallery-accounts-new-wide"
            onPress={() => {
              compact.set(false);
              page.set("accounts-new-wide");
            }}
          >
            New (wide)
          </Button>
          <Button
            testID="gallery-accounts-new-narrow"
            onPress={() => {
              compact.set(true);
              page.set("accounts-new-narrow");
            }}
          >
            New (narrow)
          </Button>
          <Button
            testID="gallery-accounts-session"
            onPress={() => {
              compact.set(false);
              page.set("accounts-session");
            }}
          >
            Session
          </Button>
          <Button
            testID="gallery-accounts-signed-out"
            onPress={() => {
              compact.set(false);
              page.set("accounts-signed-out");
            }}
          >
            Signed out
          </Button>
          <Button
            testID="gallery-accounts-single"
            onPress={() => {
              compact.set(false);
              page.set("accounts-single");
            }}
          >
            Single
          </Button>
          <Button
            testID="gallery-accounts-dual-exit"
            onPress={() => {
              compact.set(false);
              page.set("accounts-dual-exit");
            }}
          >
            Dual exit
          </Button>
          <Button
            testID="gallery-accounts-empty-models"
            onPress={() => {
              compact.set(false);
              page.set("accounts-empty-models");
            }}
          >
            Empty models
          </Button>
        </View>
        <If when={page() === "accounts-new-wide"}>
          <View testID="demo-accounts-new-wide" class="flex-1">
            <AgentAppPage title="Two accounts (new conversation · wide)">
              <AgentModelPicker
                testID="picker-accounts-new-wide"
                combined
                agents={[agyAgent, agyCliDisabled, claudeAgent]}
                providers={[readyAccount]}
                limits={sharedLimits}
                nodeResourceId="here"
                nodeName="linux-box"
                agent={accountAgent()}
                choice={accountChoice()}
                onAgentChange={(id) => {
                  accountAgent.set(id);
                  accountChoice.set({ provider: "", model: "", effort: "" });
                  void Storage.setItem(
                    "fixture-agent-account-choice",
                    JSON.stringify({
                      agent: id,
                      choice: { provider: "", model: "", effort: "" },
                    }),
                  );
                }}
                onChoiceChange={(value) => {
                  accountChoice.set(value);
                  void Storage.setItem(
                    "fixture-agent-account-choice",
                    JSON.stringify({ agent: accountAgent(), choice: value }),
                  );
                }}
              />
            </AgentAppPage>
          </View>
        </If>
        <If when={page() === "accounts-new-narrow"}>
          <View testID="demo-accounts-new-narrow" class="flex-1">
            <AgentAppPage title="Two accounts (new conversation · narrow)">
              <AgentModelPicker
                testID="picker-accounts-new-narrow"
                combined
                agents={[agyAgent, agyCliDisabled, claudeAgent]}
                providers={[readyAccount]}
                limits={sharedLimits}
                nodeResourceId="here"
                nodeName="linux-box"
                agent={accountAgent()}
                choice={accountChoice()}
                onAgentChange={(id) => {
                  accountAgent.set(id);
                  accountChoice.set({ provider: "", model: "", effort: "" });
                  void Storage.setItem(
                    "fixture-agent-account-choice",
                    JSON.stringify({
                      agent: id,
                      choice: { provider: "", model: "", effort: "" },
                    }),
                  );
                }}
                onChoiceChange={(value) => {
                  accountChoice.set(value);
                  void Storage.setItem(
                    "fixture-agent-account-choice",
                    JSON.stringify({ agent: accountAgent(), choice: value }),
                  );
                }}
              />
            </AgentAppPage>
          </View>
        </If>
        <If when={page() === "accounts-session"}>
          <View testID="demo-accounts-session" class="flex-1">
            <AgentAppPage title="Existing account session">
              <VandraModelPicker
                testID="picker-accounts-session"
                combined
                accountLocked
                agent={agyAgent}
                providers={[readyAccount]}
                limits={sharedLimits}
                nodeResourceId="here"
                nodeName="linux-box"
                value={lockedChoice()}
                onValueChange={(value) => {
                  lockedChoice.set(value);
                  void Storage.setItem("fixture-locked-choice", JSON.stringify(value));
                }}
              />
            </AgentAppPage>
          </View>
        </If>
        <If when={page() === "accounts-signed-out"}>
          <View testID="demo-accounts-signed-out" class="flex-1">
            <AgentAppPage title="Signed-out account">
              <AgentModelPicker
                testID="picker-accounts-signed-out"
                combined
                agents={[agyAgent, claudeAgent]}
                providers={[readyAccount, signedOutAccount]}
                limits={sharedLimits}
                nodeResourceId="here"
                nodeName="linux-box"
                agent="agy-acp"
                choice={{ provider: "acct-out", model: "", effort: "" }}
                onAgentChange={() => {}}
                onChoiceChange={(value) => {
                  void Storage.setItem("fixture-signedout-choice", JSON.stringify(value));
                }}
              />
              <ProvidersPage
                agents={[agyAgent, claudeAgent]}
                providers={[readyAccount, signedOutAccount]}
                limits={sharedLimits}
                nodeName="linux-box"
                onSelect={(id) => {
                  void Storage.setItem("fixture-agent-account-selected", id);
                }}
              />
              <ProviderEditor
                id={signedOutAccount.id}
                provider={signedOutAccount}
                agents={[agyAgent]}
                limits={sharedLimits}
                nodeName="linux-box"
                onCatalog={async () => create(ProviderCatalogSchema)}
                onResolve={async () => create(ProviderResolutionSchema)}
                onListModels={async () => create(ProviderModelListSchema)}
                onSave={async () => {}}
              />
              <UsagePage
                sources={[]}
                now={sampleNow}
                agents={[agyAgent]}
                providers={[readyAccount, signedOutAccount]}
                limits={sharedLimits}
                nodeName="linux-box"
              />
            </AgentAppPage>
          </View>
        </If>
        <If when={page() === "accounts-single"}>
          <View testID="demo-accounts-single" class="flex-1">
            <AgentAppPage title="Single account">
              <VandraModelPicker
                testID="picker-accounts-single"
                combined
                agent={agyAgent}
                providers={[]}
                limits={sharedLimits}
                nodeResourceId="here"
                nodeName="linux-box"
                value={singleChoice()}
                onValueChange={(value) => {
                  singleChoice.set(value);
                  void Storage.setItem("fixture-single-choice", JSON.stringify(value));
                }}
              />
            </AgentAppPage>
          </View>
        </If>
        <If when={page() === "accounts-dual-exit"}>
          <View testID="demo-accounts-dual-exit" class="flex-1">
            <AgentAppPage title="Dual exit host">
              <AgentModelPicker
                testID="picker-accounts-dual-exit"
                combined
                agents={[claudeAgent, codexAgent, agyAgent]}
                providers={dualExitProviders}
                machines={[
                  { node: "host-a", name: "Studio Mac mini" },
                  { node: "host-b", name: "Studio Mac mini", offline: true },
                ]}
                nodeResourceId="here"
                nodeName="linux-box"
                agent={dualExitAgent()}
                choice={dualExitChoice()}
                onAgentChange={(id) => {
                  dualExitAgent.set(id);
                  dualExitChoice.set({ provider: "", model: "", effort: "" });
                }}
                onChoiceChange={dualExitChoice.set}
              />
            </AgentAppPage>
          </View>
        </If>
        <If when={page() === "accounts-empty-models"}>
          <View testID="demo-accounts-empty-models" class="flex-1">
            <AgentAppPage title="Empty models layout">
              <AgentModelPicker
                testID="picker-accounts-empty-models"
                combined
                agents={[
                  create(AgentSchema, {
                    id: "agy-acp",
                    name: "Antigravity",
                    agentAccounts: true,
                    state: AgentState.READY,
                    models: [],
                  }),
                  create(AgentSchema, {
                    id: "claude",
                    name: "Claude Code",
                    providerDialects: ["anthropic.messages"],
                    state: AgentState.READY,
                    models: [],
                  }),
                ]}
                providers={[]}
                nodeResourceId="here"
                nodeName="linux-box"
                agent={accountAgent()}
                choice={{ provider: "", model: "", effort: "" }}
                onAgentChange={(id) => accountAgent.set(id)}
                onChoiceChange={() => {}}
              />
            </AgentAppPage>
          </View>
        </If>
      </View>
    </Window>
  );
});
