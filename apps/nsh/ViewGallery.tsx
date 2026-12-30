import { create } from "@bufbuild/protobuf";
import {
  AdmissionSettingsSchema,
  AgentInstallationsSchema,
  AgentSchema,
  AgentState,
  AttachmentSchema,
  AuditEventSchema,
  AuditKind,
  ChildDefaultsSchema,
  CloudflareConnectSchema,
  ConnectionPath,
  ConnectionSchema,
  DeviceSchema,
  ElsewhereSchema,
  EngineSchema,
  FileChangeKind,
  GrantSchema,
  HourUsageSchema,
  HttpsSchema,
  ImageSchema,
  InviteSchema,
  ItemSchema,
  LanSchema,
  PairingSchema,
  PasswordSchema,
  PastSessionSchema,
  PlanStatus,
  PricesSchema,
  ProjectSchema,
  ProviderCatalogSchema,
  ProviderKind,
  ProviderModelListSchema,
  ProviderResolutionSchema,
  ProviderSchema,
  RelaySourceKind,
  RelaysSchema,
  RequestSchema,
  ReviewSchema,
  SessionSchema,
  SessionState,
  SessionUsageSchema,
  SharedSchema,
  ShareLevel,
  ShareSchema,
  ShareState,
  ToolKind,
  TurnSchema,
  UpdateSchema,
  VoiceEngineKind,
  VoiceReachSchema,
  VoiceSchema,
} from "@vandra/app";
import { AgentAppPage, Button, type ComposerPart } from "agentui/native";
import { colorScheme, mount, Storage, setColorScheme, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { languagePreference } from "./src/language.ts";
import { QuestionRequest } from "./src/QuestionRequest.tsx";
import { AddMachinePage } from "./src/views/AddMachinePage.tsx";
import { AgentModelPicker } from "./src/views/AgentModelPicker.tsx";
import type { ModelSelection } from "./src/views/agentModels.ts";
import { BridgeSourcePicker } from "./src/views/BridgeSourcePicker.tsx";
import { ChildDefaultsPage } from "./src/views/ChildDefaultsPage.tsx";
import { CloudflareConnectPage } from "./src/views/CloudflareConnect.tsx";
import { ConversationRows } from "./src/views/ConversationRows.tsx";
import { DevicesPage } from "./src/views/DevicesPage.tsx";
import { ElsewhereTakeOver } from "./src/views/ElsewhereTakeOver.tsx";
import { GuestConversation } from "./src/views/GuestConversation.tsx";
import { GuestInvite } from "./src/views/GuestInvite.tsx";
import { HttpsPage } from "./src/views/HttpsPage.tsx";
import { JoiningSettings } from "./src/views/JoiningSettings.tsx";
import { LanPage } from "./src/views/LanPage.tsx";
import { MachinePage } from "./src/views/MachinePage.tsx";
import { MachinesPage } from "./src/views/MachinesPage.tsx";
import { NetworkNamePage } from "./src/views/NetworkNamePage.tsx";
import { NetworkPage } from "./src/views/NetworkPage.tsx";
import { NewConversation } from "./src/views/NewConversation.tsx";
import { NewConversationComposer } from "./src/views/NewConversationComposer.tsx";
import { OwnConfigurations } from "./src/views/OwnConfigurations.tsx";
import { PairDevicePage } from "./src/views/PairDevicePage.tsx";
import { PasswordPage } from "./src/views/PasswordPage.tsx";
import { PasteShare } from "./src/views/PasteShare.tsx";
import { PermissionView } from "./src/views/PermissionView.tsx";
import { projectDetail } from "./src/views/ProjectDetail.tsx";
import { ProjectFolders } from "./src/views/ProjectFolders.tsx";
import { ProjectPage } from "./src/views/ProjectPage.tsx";
import { ProviderEditor } from "./src/views/ProviderEditor.tsx";
import { ProviderModels } from "./src/views/ProviderModels.tsx";
import { ProvidersPage } from "./src/views/ProvidersPage.tsx";
import { RelayCodePair } from "./src/views/RelayCodePair.tsx";
import { RelayPage } from "./src/views/RelayPage.tsx";
import { ScratchPlace } from "./src/views/ScratchPlace.tsx";
import { SearchPage } from "./src/views/SearchPage.tsx";
import { SessionView } from "./src/views/SessionView.tsx";
import {
  type PictureQuality,
  SettingsPage,
  type ThemePreference,
} from "./src/views/SettingsPage.tsx";
import { ShareForm } from "./src/views/ShareForm.tsx";
import { ShareSelection } from "./src/views/ShareSelection.tsx";
import { SharingPage, type SharingView } from "./src/views/SharingPage.tsx";
import { SharingPersonPage } from "./src/views/SharingPersonPage.tsx";
import { ShownFiles } from "./src/views/ShownFiles.tsx";
import { TranscriptAttachments, TranscriptImages } from "./src/views/TranscriptMedia.tsx";
import type { ImageSource } from "./src/views/transcriptMedia.ts";
import { UpdatesPage } from "./src/views/UpdatesPage.tsx";
import { UsagePage } from "./src/views/UsagePage.tsx";
import { VoiceSettings } from "./src/views/VoiceSettings.tsx";
import { WorktreePicker } from "./src/views/WorktreePicker.tsx";

const sampleFrom = `vandra://networks/${"a".repeat(52)}/nodes/${"a".repeat(26)}/sessions/${"a".repeat(26)}`;
const sampleEnvelope = `<vandra-message from="${sampleFrom}" id="${sampleFrom}/messages/${"a".repeat(26)}" kind="ask" title="Example conversation" project="app" agent="sample" node="linux-box">\nPlease review the changes.\n</vandra-message>`;
const sampleNow = new Date(2026, 0, 3, 12).getTime();
const promptId = "user";
const items = [
  create(ItemSchema, {
    id: promptId,
    kind: {
      case: "user",
      value: {
        text: "Summarize the project.",
        images: [{ blob: "example-image", mediaType: "image/png", width: 64, height: 64 }],
      },
    },
  }),
  create(ItemSchema, {
    id: "thought",
    kind: { case: "reasoning", value: { text: "I will inspect the files." } },
  }),
  create(ItemSchema, {
    id: "call",
    kind: {
      case: "toolCall",
      value: {
        callId: "call",
        tool: "read",
        title: "Read README",
        input: '{"path":"~/code/app/README.md"}',
      },
    },
  }),
  create(ItemSchema, {
    id: "result",
    kind: {
      case: "toolResult",
      value: {
        callId: "call",
        output: "A sample project.",
        images: [{ blob: "example-image", mediaType: "image/png", width: 64, height: 64 }],
      },
    },
  }),
  create(ItemSchema, {
    id: "plan",
    kind: {
      case: "plan",
      value: {
        whole: true,
        steps: [
          { id: "read", text: "Inspect the project", status: PlanStatus.COMPLETED },
          { id: "write", text: "Summarize the findings", status: PlanStatus.IN_PROGRESS },
        ],
      },
    },
  }),
  create(ItemSchema, {
    id: "usage",
    kind: { case: "usage", value: { input: 1200n, output: 200n, priced: true, cost: 0.004 } },
  }),
  create(ItemSchema, {
    id: "compact",
    kind: { case: "compaction", value: { summary: "The project is a sample." } },
  }),
  create(ItemSchema, {
    id: "answer",
    kind: { case: "agent", value: { text: "This is **a sample project**." } },
  }),
];

const request = create(RequestSchema, {
  id: "request",
  call: "call",
  kind: {
    case: "permission",
    value: {
      title: "Read project file?",
      tool: "read",
      detail: "Review the requested access.",
      input: '{"path":"~/code/app/README.md"}',
      options: [
        { id: "allow", label: "Allow" },
        { id: "deny", label: "Deny" },
      ],
    },
  },
});

const questions = create(RequestSchema, {
  id: "questions",
  kind: {
    case: "questions",
    value: {
      questions: [
        {
          id: "format",
          text: "Which format should I use?",
          choices: [{ label: "Summary" }, { label: "Details" }],
          other: true,
        },
      ],
    },
  },
});
const sampleImage =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a7z8AAAAASUVORK5CYII=";
const demoBlue =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAABAAAAAMCAYAAABr5z2BAAAAF0lEQVR4nGOwbvr2nxLMMGrAqAHDwwAAiikFn/Pc/8kAAAAASUVORK5CYII=";
const demoTeal =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAABAAAAAMCAYAAABr5z2BAAAAF0lEQVR4nGMQ2bHsPyWYYdSAUQOGhwEAR7PU0Gp+19UAAAAASUVORK5CYII=";
const demoAmber =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAABAAAAAMCAYAAABr5z2BAAAAF0lEQVR4nGP4Oo/7PyWYYdSAUQOGhwEAvjD10CgSjxMAAAAASUVORK5CYII=";
const demoViolet =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAABAAAAAMCAYAAABr5z2BAAAAF0lEQVR4nGPojvn2nxLMMGrAqAHDwwAA1bklH7ZjvcAAAAAASUVORK5CYII=";

const imagesDemoItems = [
  create(ItemSchema, {
    id: "demo-user-1",
    kind: {
      case: "user",
      value: {
        text: "Compare both renders and check the failing chart.",
        images: [
          {
            blob: "image/demo/user-sent",
            mediaType: "image/png",
            width: 320,
            height: 200,
          },
        ],
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-read-call",
    kind: {
      case: "toolCall",
      value: {
        callId: "demo-read",
        tool: "read",
        kind: ToolKind.READ,
        title: "Read layout.css",
        input: '{"path":"~/code/app/layout.css"}',
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-read-result",
    kind: {
      case: "toolResult",
      value: {
        callId: "demo-read",
        output: "body { margin: 0; }",
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-folded-show-call",
    kind: {
      case: "toolCall",
      value: {
        callId: "demo-folded-show",
        tool: "other",
        title: "Run mcp_vandra_file_show",
        input: '{"paths":["/tmp/before.png","/tmp/after.png"]}',
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-folded-show-result",
    kind: {
      case: "toolResult",
      value: {
        callId: "demo-folded-show",
        output: JSON.stringify({
          shown: [
            {
              blob: "image/demo/folded-before",
              name: "before.png",
              type: "image/png",
              size: 18_420,
              width: 240,
              height: 150,
            },
            {
              blob: "image/demo/folded-after",
              name: "after.png",
              type: "image/png",
              size: 19_110,
              width: 240,
              height: 150,
            },
          ],
        }),
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-bash-call",
    kind: {
      case: "toolCall",
      value: {
        callId: "demo-bash",
        tool: "bash",
        kind: ToolKind.EXECUTE,
        title: "Verify layout",
        input: '{"command":"make check"}',
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-bash-result",
    kind: {
      case: "toolResult",
      value: {
        callId: "demo-bash",
        output: "All checks passed.",
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-answer-1",
    kind: {
      case: "agent",
      value: {
        text: "Both comparison captures stay visible outside the folded tool activity above.",
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-user-2",
    kind: {
      case: "user",
      value: {
        text: "Show the single image, loading, failed, and video states.",
        images: [
          {
            blob: "image/demo/user-failed",
            mediaType: "image/png",
            width: 320,
            height: 200,
          },
        ],
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-single-call",
    kind: {
      case: "toolCall",
      value: {
        callId: "demo-single",
        tool: "mcp__vandra__file_show",
        title: "Show overview",
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-single-result",
    kind: {
      case: "toolResult",
      value: {
        callId: "demo-single",
        output: JSON.stringify({
          shown: [
            {
              blob: "image/demo/single",
              name: "overview.png",
              type: "image/png",
              size: 12_800,
              width: 240,
              height: 140,
            },
          ],
        }),
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-states-call",
    kind: {
      case: "toolCall",
      value: {
        callId: "demo-states",
        tool: "file_show",
        title: "Show diagnostics",
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-states-result",
    kind: {
      case: "toolResult",
      value: {
        callId: "demo-states",
        output: JSON.stringify({
          shown: [
            {
              blob: "image/demo/loading",
              name: "pending-chart.png",
              type: "image/png",
              size: 24_500,
              width: 220,
              height: 140,
            },
            {
              blob: "image/demo/failed",
              name: "broken-shot.png",
              type: "image/png",
              size: 31_200,
              width: 220,
              height: 140,
            },
            {
              blob: "image/demo/video",
              name: "walkthrough.mp4",
              type: "video/mp4",
              size: 4_500_000,
            },
          ],
        }),
      },
    },
  }),
  create(ItemSchema, {
    id: "demo-answer-2",
    kind: {
      case: "agent",
      value: {
        text: "Above: single capture, loading placeholder with dimensions, failed image with reason and retry, and a video download card.",
      },
    },
  }),
];

mount(() => {
  setColorScheme("light");
  const page = signal("conversation");
  const relayPassword = signal(false);
  const sharingView = signal<SharingView>("overview");
  const projectQuery = signal("");
  const searchQuery = signal("");
  const compact = signal(false);
  const agent = signal<string | null>("sample");
  const model = signal<string | null>("sample-model");
  const project = signal<string | null>("app");
  const draft = signal<ComposerPart[]>([]);
  const theme = signal<ThemePreference>("system");
  const quality = signal<PictureQuality>("auto");
  const sends = signal(true);
  const machine = signal<string | null>("linux-box");
  const modelChoice = signal<ModelSelection>({ provider: "", model: "sample-model", effort: "" });
  const chosenModels = signal<Record<string, string[]>>({ openai: ["sample-model"] });
  const demoFailedState = signal<ImageSource>({ status: "error", error: "timeout" });
  void Storage.setItem("views-ready", "true");
  return (
    <Window id="views" title="View gallery" defaultSize={{ width: 960, height: 760 }}>
      <View class="flex-1 bg-background" style={{ width: compact() ? 390 : undefined }}>
        <Button
          testID="appearance"
          variant="outline"
          onPress={() => setColorScheme(colorScheme() === "dark" ? "light" : "dark")}
        >
          Appearance
        </Button>
        <Button testID="gallery-width" onPress={() => compact.set(!compact())}>
          Width
        </Button>
        <View class="flex-row flex-wrap gap-2">
          <Button testID="gallery-relay-code" onPress={() => page.set("relay-code")}>
            Relay code
          </Button>
          <Button testID="gallery-project-defaults" onPress={() => page.set("project-defaults")}>
            Project defaults
          </Button>
          <Button testID="gallery-defaults" onPress={() => page.set("defaults")}>
            Defaults
          </Button>
          <Button testID="gallery-diff" onPress={() => page.set("diff")}>
            Diff
          </Button>
          <Button testID="gallery-machines" onPress={() => page.set("machines")}>
            Machines
          </Button>
          <Button testID="gallery-providers" onPress={() => page.set("providers")}>
            Providers
          </Button>
          <Button testID="gallery-provider-models" onPress={() => page.set("provider-models")}>
            Provider models
          </Button>
          <Button testID="gallery-provider-editor" onPress={() => page.set("provider-editor")}>
            Edit provider
          </Button>
          <Button testID="gallery-provider-delete" onPress={() => page.set("provider-delete")}>
            Delete provider
          </Button>
          <Button
            testID="gallery-provider-uncertain"
            onPress={() => page.set("provider-uncertain")}
          >
            Provider outcome
          </Button>
          <Button testID="gallery-envelope" onPress={() => page.set("envelope")}>
            Message envelope
          </Button>
          <Button testID="gallery-search" onPress={() => page.set("search")}>
            Search
          </Button>
          <Button testID="gallery-sharing-person" onPress={() => page.set("sharing-person")}>
            Guest details
          </Button>
          <Button testID="gallery-relay-launch" onPress={() => page.set("relay-launch")}>
            Relay setup
          </Button>
          <Button testID="gallery-worker" onPress={() => page.set("worker")}>
            Worker
          </Button>
          <Button testID="gallery-cloudflare-help" onPress={() => page.set("cloudflare-help")}>
            Relay help
          </Button>
          <Button testID="gallery-cloudflare" onPress={() => page.set("cloudflare")}>
            Cloudflare
          </Button>
          <Button testID="gallery-folders" onPress={() => page.set("folders")}>
            Folders
          </Button>
          <Button testID="gallery-elsewhere" onPress={() => page.set("elsewhere")}>
            Take over
          </Button>
          <Button testID="gallery-guest-invite" onPress={() => page.set("guest-invite")}>
            Guest invite
          </Button>
          <Button testID="gallery-paste-share" onPress={() => page.set("paste-share")}>
            Open share
          </Button>
          <Button testID="gallery-voice" onPress={() => page.set("voice")}>
            Voice
          </Button>
          <Button testID="gallery-guest" onPress={() => page.set("guest")}>
            Guest
          </Button>
          <Button testID="gallery-share-selection" onPress={() => page.set("share-selection")}>
            Select share
          </Button>
          <Button testID="gallery-share-form" onPress={() => page.set("share-form")}>
            Share form
          </Button>
          <Button testID="gallery-sharing" onPress={() => page.set("sharing")}>
            Sharing
          </Button>
          <Button testID="gallery-pair-device" onPress={() => page.set("pair-device")}>
            Pair device
          </Button>
          <Button testID="gallery-lan" onPress={() => page.set("lan")}>
            LAN
          </Button>
          <Button testID="gallery-https" onPress={() => page.set("https")}>
            HTTPS
          </Button>
          <Button testID="gallery-joining" onPress={() => page.set("joining")}>
            Joining
          </Button>
          <Button testID="gallery-password" onPress={() => page.set("password")}>
            Password
          </Button>
          <Button testID="gallery-relays" onPress={() => page.set("relays")}>
            Relays
          </Button>
          <Button testID="gallery-network-name" onPress={() => page.set("network-name")}>
            Network name
          </Button>
          <Button testID="gallery-add-machine" onPress={() => page.set("add-machine")}>
            Add machine
          </Button>
          <Button testID="gallery-worktree" onPress={() => page.set("worktree")}>
            Worktree
          </Button>
          <Button testID="gallery-project" onPress={() => page.set("project")}>
            Project
          </Button>
          <Button testID="gallery-updates" onPress={() => page.set("updates")}>
            Updates
          </Button>
          <Button testID="gallery-own-config" onPress={() => page.set("own-config")}>
            Own configuration
          </Button>
          <Button testID="gallery-bridge" onPress={() => page.set("bridge")}>
            Bridge
          </Button>
          <Button testID="gallery-agent" onPress={() => page.set("agent")}>
            Agent
          </Button>
          <Button testID="gallery-devices" onPress={() => page.set("devices")}>
            Devices
          </Button>
          <Button testID="gallery-usage" onPress={() => page.set("usage")}>
            Usage
          </Button>
          <Button testID="gallery-settings" onPress={() => page.set("settings")}>
            Settings
          </Button>
          <Button testID="gallery-conversation" onPress={() => page.set("conversation")}>
            Conversation
          </Button>
          <Button testID="gallery-rows" onPress={() => page.set("rows")}>
            Sessions
          </Button>
          <Button testID="gallery-machine" onPress={() => page.set("machine")}>
            Machine
          </Button>
          <Button testID="gallery-network" onPress={() => page.set("network")}>
            Network
          </Button>
          <Button testID="gallery-media" onPress={() => page.set("media")}>
            Media
          </Button>
          <Button testID="gallery-images" onPress={() => page.set("images")}>
            Images
          </Button>
          <Button testID="gallery-shown" onPress={() => page.set("shown")}>
            Shown files
          </Button>
          <Button testID="gallery-questions" onPress={() => page.set("questions")}>
            Questions
          </Button>
          <Button testID="gallery-new" onPress={() => page.set("new")}>
            New
          </Button>
        </View>
        <If when={page() === "project-defaults"}>
          <ChildDefaultsPage
            project
            held={create(ChildDefaultsSchema, { agents: [{ agent: "sample", effort: "high" }] })}
            network={create(ChildDefaultsSchema, {
              agent: "sample",
              agents: [{ agent: "sample", model: { provider: "", model: "sample-model" } }],
            })}
            agents={[
              create(AgentSchema, {
                id: "sample",
                name: "Sample agent",
                models: [
                  {
                    id: "sample-model",
                    name: "Sample model",
                    efforts: [{ id: "high", name: "High" }],
                  },
                ],
              }),
            ]}
            providers={[]}
            onChange={async (next) => {
              await Storage.setItem("fixture-project-defaults", JSON.stringify(next));
            }}
          />
        </If>
        <If when={page() === "defaults"}>
          <ChildDefaultsPage
            held={create(ChildDefaultsSchema, {
              agents: [
                {
                  agent: "sample",
                  model: { provider: "acme", model: "sample-model" },
                  effort: "high",
                },
              ],
            })}
            agents={[
              create(AgentSchema, {
                id: "sample",
                name: "Sample agent",
                providerDialects: ["openai.responses"],
                models: [
                  {
                    id: "sample-model",
                    name: "Sample model",
                    efforts: [{ id: "high", name: "High" }],
                  },
                ],
              }),
            ]}
            providers={[
              create(ProviderSchema, {
                id: "acme",
                name: "Acme",
                kind: ProviderKind.ENDPOINT,
                dialects: ["openai.responses"],
                models: { "openai.responses": { ids: ["sample-model"] } },
              }),
            ]}
            onChange={async (next) => {
              await Storage.setItem("fixture-defaults", JSON.stringify(next));
            }}
          />
        </If>
        <If when={page() === "diff"}>
          <SessionView
            items={[
              create(ItemSchema, {
                id: "edit",
                kind: {
                  case: "toolCall",
                  value: {
                    callId: "edit",
                    tool: "edit",
                    title: "Edit files",
                    kind: ToolKind.EDIT,
                    input: '{"path":"~/code/app/example.ts"}',
                    changes: [
                      {
                        path: "src/example.ts",
                        kind: FileChangeKind.UPDATE,
                        diff: "@@ -1,2 +1,2 @@\n-const before = 1;\n+const after = 2;\n export {}\n",
                      },
                      {
                        path: "src/new.ts",
                        kind: FileChangeKind.ADD,
                        diff: "export const example = 1;\n",
                        diffTruncated: true,
                      },
                    ],
                  },
                },
              }),
              create(ItemSchema, {
                id: "edit-result",
                kind: {
                  case: "toolResult",
                  value: { callId: "edit", output: "Updated sample files." },
                },
              }),
            ]}
            requests={[]}
            running={false}
            connected
            moreHistory={false}
            loadingHistory={false}
            historyLimited={false}
            onLoadEarlier={() => {}}
          />
        </If>
        <If when={page() === "machines"}>
          <MachinesPage
            machines={[
              { id: "linux-box", name: "linux-box", os: "linux", connection: "connected" },
              { id: "example", name: "example", os: "macos", connection: "disconnected" },
            ]}
            ownId="linux-box"
            onMachine={(id) => {
              void Storage.setItem("fixture-machine-open", id);
            }}
          />
        </If>
        <If when={page() === "agent"}>
          <AgentModelPicker
            agents={[
              create(AgentSchema, {
                id: "sample",
                name: "Sample agent",
                providerDialects: ["openai.responses"],
                models: [
                  {
                    id: "sample-model",
                    name: "Sample model",
                    efforts: [{ id: "high", name: "High" }],
                  },
                ],
              }),
            ]}
            providers={[
              create(ProviderSchema, {
                id: "acme",
                name: "Acme",
                kind: ProviderKind.ENDPOINT,
                dialects: ["openai.responses"],
                models: { "openai.responses": { ids: ["sample-model", "another-model"] } },
              }),
            ]}
            agent={agent() ?? ""}
            choice={modelChoice()}
            onAgentChange={agent.set}
            onChoiceChange={(value) => {
              modelChoice.set(value);
              void Storage.setItem("fixture-model", JSON.stringify(value));
            }}
          />
        </If>
        <If when={page() === "worktree"}>
          <AgentAppPage title="New conversation">
            <ScratchPlace path="~/code/scratch" onChoose={() => {}} />
            <WorktreePicker
              checkout={{ path: "~/code/app", branch: "main" }}
              branches={["main", "feature"]}
              value={{ fresh: true, branch: "sample", from: "main" }}
              onChange={() => {}}
            />
          </AgentAppPage>
        </If>
        <If when={page() === "project"}>
          <ProjectPage
            project={create(ProjectSchema, { path: "~/code/app" })}
            synced
            sessions={[]}
            requests={[]}
            mentions={{
              query: projectQuery().trim(),
              rows: projectQuery().trim()
                ? [
                    {
                      id: "mention-example",
                      title: "Example mention",
                      excerpt: "A sample mention in the conversation",
                      target: { session: "example-session" },
                    },
                  ]
                : [],
            }}
            onSearch={(value) => projectQuery.set(value)}
            onOpenMention={(row) => {
              void Storage.setItem("fixture-project-mention", row.id);
            }}
            spent="$1.20"
            past={[
              create(PastSessionSchema, {
                id: "past-example",
                native: "native-example",
                cwd: "~/code/app",
                title: "Earlier example",
                branch: "main",
                updatedMs: BigInt(sampleNow),
              }),
            ]}
            onPast={(entry) => {
              void Storage.setItem("fixture-past-view", entry.id);
            }}
            onForkPast={(entry) => {
              void Storage.setItem("fixture-past-fork", entry.id);
            }}
            branch="main"
            machine="linux-box"
            onSession={() => {}}
            onRemove={() => {}}
          />
        </If>
        <If when={page() === "updates"}>
          <UpdatesPage
            app={{ installed: "1.0.0", state: "available", available: "1.1.0" }}
            updateAllCount={1}
            onInstallApp={() => {
              void Storage.setItem("fixture-app-update", "true");
            }}
            onUpdateAll={() => {
              void Storage.setItem("fixture-update-all", "true");
            }}
            nodes={[
              {
                key: "node-example",
                name: "linux-box",
                update: create(UpdateSchema, {
                  version: "1.0.0",
                  available: "1.1.0",
                  autoCheck: true,
                }),
              },
            ]}
            onCheck={() => {}}
            onInstall={() => {}}
            onAutoCheck={() => {}}
          />
        </If>
        <If when={page() === "own-config"}>
          <OwnConfigurations
            nodeName="linux-box"
            agents={[
              create(AgentSchema, {
                id: "sample",
                name: "Sample agent",
                providerDialects: ["openai.responses"],
              }),
            ]}
            onChange={(agent, off) => {
              void Storage.setItem("fixture-own-change", `${agent}:${off}`);
            }}
          />
        </If>
        <If when={page() === "bridge"}>
          <AgentAppPage title="Example">
            <BridgeSourcePicker
              machines={[
                {
                  id: "node-example",
                  name: "linux-box",
                  engines: [
                    create(EngineSchema, {
                      agent: "sample",
                      name: "Sample agent",
                      models: [{ id: "sample-model" }],
                    }),
                  ],
                },
              ]}
              onChange={(value) => {
                void Storage.setItem("fixture-bridge", value.node);
              }}
            />
          </AgentAppPage>
        </If>
        <If when={page() === "add-machine"}>
          <AddMachinePage
            invite={create(InviteSchema, {
              links: ["https://example.com/invite/example"],
              expiresMs: BigInt(sampleNow + 60000),
            })}
            now={sampleNow}
            onOpenUrl={(url) => {
              void Storage.setItem("fixture-machine-download", url);
            }}
            onNewInvite={() => {
              void Storage.setItem("fixture-machine-invite", "renew");
            }}
          />
        </If>
        <If when={page() === "lan"}>
          <LanPage
            lan={create(LanSchema, { enabled: true, urls: ["http://example.com:8080"] })}
            onChange={(value) => {
              void Storage.setItem("fixture-lan", String(value));
            }}
          />
        </If>
        <If when={page() === "joining"}>
          <AgentAppPage title="Network">
            <JoiningSettings
              password={create(PasswordSchema, { enabled: true })}
              onPasswordChange={async () => {
                await Storage.setItem("fixture-joining-password", "changed");
              }}
              methods={[
                create(AdmissionSettingsSchema, {
                  id: "oidc",
                  name: "OpenID Connect",
                  enabled: true,
                  active: true,
                  schemaJson: new TextEncoder().encode(
                    JSON.stringify({
                      type: "object",
                      properties: {
                        origin: { type: "string", title: "Origin", maxLength: 128 },
                        clientSecret: {
                          type: "string",
                          title: "Client secret",
                          secret: true,
                          maxLength: 128,
                        },
                        providers: {
                          type: "array",
                          maxItems: 4,
                          items: {
                            type: "object",
                            properties: {
                              name: { type: "string", maxLength: 64 },
                              clientSecret: { type: "string", secret: true, maxLength: 128 },
                            },
                          },
                        },
                      },
                      required: ["origin"],
                    }),
                  ),
                  valuesJson: new TextEncoder().encode(
                    JSON.stringify({
                      origin: "https://example.com",
                      providers: [{ name: "first" }, { name: "second" }],
                    }),
                  ),
                  secrets: { "/clientSecret": true },
                }),
              ]}
              onConfigure={async (id, enabled, values, secrets) => {
                await Storage.setItem(
                  "fixture-joining",
                  JSON.stringify({
                    id,
                    enabled,
                    values: JSON.parse(new TextDecoder().decode(values)),
                    secretEdited: Object.hasOwn(secrets, "/clientSecret"),
                    secretPaths: Object.keys(secrets).sort(),
                  }),
                );
                return create(AdmissionSettingsSchema, {
                  id,
                  enabled,
                  secrets: { "/clientSecret": true },
                });
              }}
            />
          </AgentAppPage>
        </If>
        <If when={page() === "https"}>
          <HttpsPage
            https={create(HttpsSchema, {
              listen: ":7443",
              certFile: "/example/cert",
              keyFile: "/example/key",
            })}
            onChange={(value) => {
              void Storage.setItem("fixture-https", value.listen);
            }}
          />
        </If>
        <If when={page() === "password"}>
          <PasswordPage
            password={create(PasswordSchema)}
            onChange={async () => {
              await Storage.setItem("fixture-password", "saved");
            }}
          />
        </If>
        <If when={page() === "relays"}>
          <RelayPage
            relays={create(RelaysSchema, {
              urls: [
                "wss://one.example.com/",
                "wss://two.example.com/",
                "wss://three.example.com/",
              ],
            })}
            onChange={async (urls) => {
              await Storage.setItem("fixture-relays", String(urls.length));
              await Storage.setItem("fixture-relay-order", JSON.stringify(urls));
            }}
          />
        </If>
        <If when={page() === "network-name"}>
          <NetworkNamePage
            name="acme"
            onChange={(value) => {
              void Storage.setItem("fixture-network-name", value);
            }}
          />
        </If>
        <If when={page() === "pair-device"}>
          <PairDevicePage
            now={sampleNow}
            onBack={() => void Storage.setItem("fixture-pair-back", "true")}
            invite={create(InviteSchema, {
              links: ["https://example.com/invite/example"],
              expiresMs: BigInt(sampleNow + 60000),
              reach: "ABC123",
            })}
            arrivals={[create(DeviceSchema, { key: "example-device", name: "sam" })]}
            pairings={[
              create(PairingSchema, {
                id: "example-pair",
                name: "sam",
                code: "123456",
                expiresMs: BigInt(sampleNow + 60000),
              }),
            ]}
            onAnswerPairing={(id, allow) => {
              void Storage.setItem("fixture-pair-answer", `${id}:${allow}`);
            }}
          />
        </If>
        <If when={page() === "envelope"}>
          <SessionView
            items={[
              create(ItemSchema, {
                id: "example-envelope",
                kind: { case: "user", value: { text: sampleEnvelope } },
              }),
              create(ItemSchema, {
                id: "example-retry",
                kind: {
                  case: "user",
                  value: { text: '<vandra-retry attempt="1" of="3">Retrying</vandra-retry>' },
                },
              }),
            ]}
            canOpenMessageParty={(uri) => uri === sampleFrom}
            onOpenMessageParty={() => {
              void Storage.setItem("fixture-message-party-open", "true");
            }}
            requests={[]}
            running={false}
            connected
            moreHistory={false}
            loadingHistory={false}
            historyLimited={false}
            onLoadEarlier={() => {}}
          />
        </If>
        <If when={page() === "search"}>
          <SearchPage
            query={searchQuery()}
            resultQuery={searchQuery().trim()}
            rows={
              searchQuery().trim()
                ? [
                    {
                      id: "example-hit",
                      node: "example-node",
                      machine: "linux-box",
                      title: "Example conversation",
                      excerpt: "A sample mention",
                      target: { session: "example-session" },
                    },
                  ]
                : []
            }
            onQuery={searchQuery.set}
            onOpen={(row) => {
              void Storage.setItem("fixture-search-result", row.id);
            }}
          />
        </If>
        <If when={page() === "sharing-person"}>
          <SharingPersonPage
            person="01"
            name="sam"
            now={sampleNow}
            outgoing={[
              {
                node: "linux-box",
                row: create(ShareSchema, {
                  id: new Uint8Array([2]),
                  grantee: new Uint8Array([1]),
                  granteeName: "sam",
                  session: "sample",
                  title: "Example",
                  state: ShareState.ACTIVE,
                }),
              },
            ]}
            incoming={[]}
            audit={[
              {
                node: "linux-box",
                row: create(AuditEventSchema, {
                  id: "sample-event",
                  atMs: BigInt(sampleNow),
                  kind: 10,
                  guest: { name: "sam", network: new Uint8Array([1]) },
                }),
              },
            ]}
            onRevokeAll={() => {}}
          />
        </If>
        <If when={page() === "relay-launch"}>
          <RelayPage
            relays={create(RelaysSchema, {})}
            onCloudflare={() => {
              void Storage.setItem("fixture-relay-launch", "true");
            }}
          />
        </If>
        <If when={page() === "worker"}>
          <RelayPage
            relays={create(RelaysSchema, {
              urls: ["wss://example.com/"],
              sources: [
                {
                  kind: RelaySourceKind.CLOUDFLARE,
                  cloudflare: { account: "example", script: "sample" },
                },
              ],
              cloudflare: { connected: true, account: "example", script: "sample" },
            })}
            onChange={async () => {}}
            onDisconnectCloudflare={async (remove) => {
              await Storage.setItem("fixture-worker-delete", String(remove));
            }}
          />
        </If>
        <If when={page() === "cloudflare-help"}>
          <CloudflareConnectPage
            relays={create(RelaysSchema, { cloudflare: { tokenUrl: "https://example.com/token" } })}
            onOpenUrl={() => {}}
            onConnect={async () => undefined}
            onClose={() => {}}
          />
        </If>
        <If when={page() === "cloudflare"}>
          <CloudflareConnectPage
            answer={create(CloudflareConnectSchema, {
              accounts: [
                { id: "example-one", name: "acme" },
                { id: "example-two", name: "example" },
              ],
            })}
            onConnect={async (_token, account) => {
              await Storage.setItem("fixture-cloudflare-account", account ?? "");
              return undefined;
            }}
            onClose={() => {}}
          />
        </If>
        <If when={page() === "folders"}>
          <ProjectFolders
            open
            folder={{
              id: "/example",
              name: "example",
              directory: true,
              children: [{ id: "/example/app", name: "app", directory: true }],
            }}
            selected="/example"
            hidden={false}
            onOpenChange={() => {}}
            onHiddenChange={() => {}}
            onSelect={() => {}}
            onNavigate={() => {}}
            onLoad={() => {}}
            onChoose={() => {}}
          />
        </If>
        <If when={page() === "elsewhere"}>
          <AgentAppPage title="Example conversation">
            <ElsewhereTakeOver
              elsewhere={create(ElsewhereSchema, { busy: true, terminal: true })}
              onTakeOver={() => {}}
            />
          </AgentAppPage>
        </If>
        <If when={page() === "guest-invite"}>
          <GuestInvite
            grant={create(GrantSchema, {
              title: "Example conversation",
              sharer: "sam",
              level: ShareLevel.VIEW,
              scope: { kind: { case: "snapshot", value: "example" } },
            })}
            anonymous
            initialName="sam"
            onOpen={() => {}}
          />
        </If>
        <If when={page() === "paste-share"}>
          <AgentAppPage title="Shared with me">
            <PasteShare onOpen={() => {}} />
          </AgentAppPage>
        </If>
        <If when={page() === "voice"}>
          <VoiceSettings
            held={create(VoiceSchema, {
              kind: VoiceEngineKind.WS,
              ws: { urls: ["wss://example.com/speech"] },
            })}
            machines={[
              {
                key: "example-node",
                name: "linux-box",
                reach: create(VoiceReachSchema, {
                  reachable: true,
                  url: "wss://example.com/speech",
                  latencyMs: 24,
                }),
              },
            ]}
            onSave={async () => {}}
            onRemove={async () => {}}
          />
        </If>
        <If when={page() === "guest"}>
          <GuestConversation
            title="Example conversation"
            sharer="sam"
            level={ShareLevel.VIEW}
            expiresMs={0n}
            state="connected"
            session={{
              items,
              media: { "example-image": { src: sampleImage, status: "done" } },
              turnRecords: [
                create(TurnSchema, {
                  id: "guest-turn",
                  epoch: new Uint8Array([1]),
                  start: 0n,
                  guest: { name: "sam", anonymous: true },
                }),
              ],
              itemOffsets: new Map([[promptId, 1n]]),
              transcriptEpoch: new Uint8Array([1]),
              requests: [],
              running: false,
              connected: true,
              moreHistory: false,
              loadingHistory: false,
              historyLimited: false,
              onLoadEarlier: () => {},
            }}
            onRemove={() => {}}
          />
        </If>
        <If when={page() === "share-selection"}>
          <ShareSelection
            items={items}
            media={{ "example-image": { src: sampleImage, status: "done" } }}
            onCancel={() => {}}
            onSelect={(scope) => {
              void Storage.setItem("fixture-share-scope", JSON.stringify(scope));
            }}
          />
        </If>
        <If when={page() === "share-form"}>
          <AgentAppPage title="Share conversation">
            <ShareForm
              scope={{ kind: "whole" }}
              now={() => sampleNow}
              onSelectScope={() => {}}
              onCreate={async () => "https://example.com/share/sample"}
            />
          </AgentAppPage>
        </If>
        <If when={page() === "relay-code"}>
          <AgentAppPage title="Join your network">
            <RelayCodePair
              relay="example.com"
              passwordRequired={relayPassword()}
              onResolve={(code) => {
                void Storage.setItem("fixture-relay-code", code);
                relayPassword.set(true);
              }}
              onPair={() => {
                void Storage.setItem("fixture-relay-paired", "true");
              }}
            />
          </AgentAppPage>
        </If>
        <If when={page() === "sharing"}>
          <View class="flex-row gap-2">
            <Each of={["overview", "by-me", "with-me", "reviews", "activity"] as SharingView[]}>
              {(view) => (
                <Button testID={`sharing-${view()}`} onPress={() => sharingView.set(view())}>
                  {view()}
                </Button>
              )}
            </Each>
          </View>
          <SharingPage
            view={sharingView()}
            now={sampleNow}
            outgoing={[
              {
                node: "linux-box",
                row: create(ShareSchema, {
                  id: new Uint8Array([1]),
                  session: "sample",
                  title: "Example",
                  granteeName: "sam",
                  state: ShareState.ACTIVE,
                }),
              },
            ]}
            incoming={[
              {
                id: "shared-example",
                nodes: ["linux-box"],
                state: "reachable",
                shared: create(SharedSchema, {
                  grant: {
                    session: "shared-session",
                    title: "Shared example",
                    sharer: "sam",
                    level: ShareLevel.VIEW,
                    expiresMs: 0n,
                  },
                }),
              },
            ]}
            reviews={[
              {
                node: "linux-box",
                row: create(ReviewSchema, {
                  id: "sample-review",
                  session: "sample",
                  text: "Please review this.",
                  guest: { name: "sam", anonymous: true },
                  attachments: [{ name: "notes.txt", blob: "example" }],
                }),
              },
            ]}
            audit={[
              {
                node: "linux-box",
                row: create(AuditEventSchema, {
                  id: "sample-event",
                  atMs: BigInt(sampleNow),
                  kind: AuditKind.GUEST_SENT,
                  session: "sample",
                  reason: "example connection",
                  guest: { name: "sam", anonymous: true },
                }),
              },
              {
                node: "linux-box",
                row: create(AuditEventSchema, {
                  id: "sample-view",
                  atMs: BigInt(sampleNow),
                  kind: AuditKind.GUEST_VIEWED,
                  guest: { name: "sam" },
                }),
              },
            ]}
            sessionTitle={() => "Example conversation"}
            onOpenPerson={(id) => {
              void Storage.setItem("fixture-activity-person", id);
            }}
            onOpenSession={(node, id) => {
              void Storage.setItem("fixture-activity-session", `${node}:${id}`);
            }}
            onReview={(node, id, allow) => {
              void Storage.setItem("fixture-review", `${node}:${id}:${allow}`);
            }}
            onRevoke={(node) => {
              void Storage.setItem("fixture-revoke-share", node);
            }}
          />
        </If>
        <If when={page() === "providers"}>
          <ProvidersPage
            providers={[
              create(ProviderSchema, {
                id: "example",
                name: "Example",
                kind: ProviderKind.ENDPOINT,
                dialects: ["openai"],
                models: { openai: { ids: ["sample-model"] } },
              }),
            ]}
            onSelect={(id) => {
              void Storage.setItem("fixture-provider-selected", id);
            }}
            onAdd={() => {
              void Storage.setItem("fixture-provider-add", "true");
            }}
          />
        </If>
        <If when={page() === "provider-models"}>
          <AgentAppPage title="Example">
            <ProviderModels
              dialects={["openai"]}
              listed={{ openai: ["sample-model", "another-model"] }}
              chosen={chosenModels()}
              onChange={(value) => {
                chosenModels.set(value);
                void Storage.setItem("fixture-provider-models", JSON.stringify(value));
              }}
              onFetch={() => {
                void Storage.setItem("fixture-provider-fetch", "true");
              }}
            />
          </AgentAppPage>
        </If>
        <If when={page() === "provider-editor" || page() === "provider-delete"}>
          <ProviderEditor
            id="example"
            provider={
              page() === "provider-delete"
                ? create(ProviderSchema, {
                    id: "example",
                    name: "Example",
                    kind: ProviderKind.ENDPOINT,
                  })
                : undefined
            }
            nodeName="linux-box"
            agents={[create(AgentSchema, { id: "sample", providerDialects: ["openai.responses"] })]}
            onCatalog={async () => create(ProviderCatalogSchema)}
            onResolve={async () => create(ProviderResolutionSchema)}
            onListModels={async () =>
              create(ProviderModelListSchema, {
                listed: { "openai.responses": { ids: ["sample-model"] } },
              })
            }
            onSave={async (value) => {
              await Storage.setItem("fixture-provider-save", value.name);
            }}
            onDelete={async (id) => {
              await Storage.setItem("fixture-provider-delete", id);
            }}
          />
        </If>
        <If when={page() === "provider-uncertain"}>
          <ProviderEditor
            id="example-uncertain"
            nodeName="linux-box"
            agents={[create(AgentSchema, { id: "sample", providerDialects: ["openai.responses"] })]}
            commands={new Map([["example-uncertain", { operation: "save", phase: "uncertain" }]])}
            onCheckCommand={async (id) => {
              await Storage.setItem("fixture-provider-check", id);
            }}
            onCatalog={async () => create(ProviderCatalogSchema)}
            onResolve={async () => create(ProviderResolutionSchema)}
            onListModels={async () => create(ProviderModelListSchema)}
            onSave={async () => {
              await Storage.setItem("fixture-provider-duplicate", "true");
            }}
          />
        </If>
        <If when={page() === "devices"}>
          <DevicesPage
            devices={[
              create(DeviceSchema, {
                key: "sample-device",
                name: "sam",
                os: "ios",
                online: true,
                temporary: true,
                expiresMs: BigInt(sampleNow + 7200000),
              }),
              create(DeviceSchema, {
                key: "sample-other",
                name: "example",
                os: "windows",
                expiresMs: BigInt(sampleNow + 86400000),
              }),
              create(DeviceSchema, { key: "sample-uncertain", name: "example tablet", os: "ios" }),
            ]}
            commands={new Map([["sample-uncertain", { operation: "revoke", phase: "uncertain" }]])}
            onCheckCommand={async (key) => {
              await Storage.setItem("fixture-device-check", key);
            }}
            ownKey="sample-device"
            now={sampleNow}
            onRename={async (key, name) => {
              await Storage.setItem("fixture-device-rename", `${key}:${name}`);
            }}
            onRevoke={async (key) => {
              await Storage.setItem("fixture-device-revoke", key);
            }}
            onKeep={async (key) => {
              await Storage.setItem("fixture-device-keep", key);
            }}
          />
        </If>
        <If when={page() === "usage"}>
          <UsagePage
            now={sampleNow}
            prices={create(PricesSchema, { source: "catalog", models: 42n })}
            onPriceSourceChange={async (source) => {
              await Storage.setItem("fixture-price-source", source);
            }}
            sources={[
              {
                key: "sample",
                name: "linux-box",
                loose: new Set(),
                hours: [
                  create(HourUsageSchema, {
                    hourMs: BigInt(sampleNow - 3600000),
                    cwd: "~/code/app",
                    usage: {
                      model: "sample",
                      cost: 1.2,
                      requests: 12n,
                      unpriced: 1n,
                      tokens: { input: 10000n, output: 2000n },
                    },
                  }),
                  create(HourUsageSchema, {
                    hourMs: BigInt(sampleNow - 86400000),
                    cwd: "~/code/app",
                    usage: {
                      model: "sample",
                      cost: 0.7,
                      requests: 6n,
                      tokens: { input: 5000n, output: 1000n },
                    },
                  }),
                ],
              },
            ]}
          />
        </If>
        <If when={page() === "settings"}>
          <SettingsPage
            language={languagePreference()}
            onLanguageChange={languagePreference.set}
            theme={theme()}
            onThemeChange={(value) => {
              theme.set(value);
              void Storage.setItem("fixture-theme", value);
            }}
            pictureQuality={quality()}
            onPictureQualityChange={quality.set}
            enterSends={sends()}
            onEnterSendsChange={sends.set}
          />
        </If>
        <If when={page() === "shown"}>
          <ShownFiles
            media={[
              {
                blob: "image/example/clip",
                name: "clip.mp4",
                mediaType: "video/mp4",
                size: 64,
                width: 64,
                height: 48,
              },
            ]}
            files={[
              { blob: "image/example/file", name: "report.txt", mediaType: "text/plain", size: 42 },
            ]}
            onLoadMedia={(blob) => {
              void Storage.setItem("fixture-load", blob);
            }}
            onDownload={(file) => {
              void Storage.setItem("fixture-download", file.blob);
            }}
          />
        </If>
        <If when={page() === "media"}>
          <TranscriptAttachments
            onDownloadFile={(file) => {
              void Storage.setItem("fixture-attachment-download", JSON.stringify(file));
            }}
            attachments={[
              create(AttachmentSchema, {
                blob: "file",
                name: "notes.txt",
                mediaType: "text/plain",
                size: 42n,
              }),
              create(AttachmentSchema, {
                blob: "upload/example",
                name: "picture.png",
                image: create(ImageSchema, {
                  blob: "image/example/picture",
                  mediaType: "image/png",
                  size: 64n,
                }),
              }),
            ]}
          />
          <TranscriptImages
            images={[create(ImageSchema, { blob: "example-image", width: 64, height: 64 })]}
            media={{ "example-image": { src: sampleImage, status: "done" } }}
          />
        </If>
        <If when={page() === "questions"}>
          <QuestionRequest
            request={questions}
            connected
            onAnswer={async (_id, answers) => {
              await Storage.setItem("fixture-answers", JSON.stringify(answers));
            }}
          />
        </If>
        <If when={page() === "machine"}>
          <MachinePage
            name="linux-box"
            os="linux"
            connection="connected"
            agents={[
              create(AgentSchema, {
                id: "sample",
                name: "Sample agent",
                version: "1.0",
                state: AgentState.READY,
                account: { label: "Sample account", email: "sam@example.com" },
                installation: "sample-install",
              }),
            ]}
            installations={
              new Map([
                [
                  "sample",
                  create(AgentInstallationsSchema, {
                    candidates: [{ id: "sample-install", path: "~/code/app/agent" }],
                  }),
                ],
              ])
            }
            projects={[create(ProjectSchema, { path: "~/code/app" })]}
            sessions={[]}
            requests={[]}
            onProject={() => {}}
            onSession={() => {}}
            onLan={() => {}}
            onHttps={() => {}}
            onPassword={() => {}}
          />
        </If>
        <If when={page() === "network"}>
          <NetworkPage
            name="acme"
            machines={[{ id: "machine", name: "linux-box", os: "linux", connection: "connected" }]}
            devices={[
              create(DeviceSchema, {
                key: "sample-device",
                name: "sam",
                os: "ios",
                online: true,
                temporary: true,
                expiresMs: BigInt(sampleNow + 7200000),
              }),
              create(DeviceSchema, {
                key: "sample-other",
                name: "example",
                os: "windows",
                expiresMs: BigInt(sampleNow + 86400000),
              }),
              create(DeviceSchema, { key: "sample-android", name: "android", os: "android" }),
            ]}
            relays={["https://relay.example.com"]}
            connections={
              new Map([
                [
                  "machine",
                  [
                    create(ConnectionSchema, { relay: "https://relay.example.com" }),
                    create(ConnectionSchema, {
                      peer: "sample-device",
                      path: ConnectionPath.RELAYED,
                      via: "https://relay.example.com",
                    }),
                  ],
                ],
              ])
            }
            ownKey="sample-device"
            now={sampleNow}
            onMachine={() => {}}
            onDevices={() => {}}
            onPairDevice={() => {}}
            onRelays={() => {}}
          />
        </If>
        <If when={page() === "rows"}>
          <ConversationRows
            sessions={[
              create(SessionSchema, {
                id: "active",
                title: "Review changes",
                state: SessionState.RUNNING,
                createdMs: BigInt(sampleNow - 60000),
              }),
              create(SessionSchema, {
                id: "recent",
                title: "Example conversation",
                agent: "sample",
                native: "one",
                branch: "example",
                createdMs: BigInt(sampleNow - 3600000),
              }),
              create(SessionSchema, {
                id: "older",
                title: "Earlier conversation",
                createdMs: BigInt(sampleNow - 86400000),
              }),
            ]}
            requests={[]}
            usage={[
              create(SessionUsageSchema, {
                agent: "sample",
                native: "one",
                updatedMs: BigInt(sampleNow - 1800000),
                models: [{ cost: 0.12 }],
              }),
            ]}
            now={sampleNow}
            onSelect={() => {}}
          />
        </If>
        <If when={page() === "new"}>
          <NewConversation
            machines={[
              { id: "linux-box", name: "linux-box", os: "linux", connection: "connected" },
              { id: "example", name: "example", os: "macos", connection: "connected" },
              { id: "offline", name: "offline", connection: "disconnected" },
            ]}
            machine={machine()}
            onMachineChange={(id) => {
              machine.set(id);
              void Storage.setItem("fixture-machine", id);
            }}
            agents={[{ id: "sample", label: "Sample agent" }]}
            agent={agent()}
            onAgentChange={agent.set}
            models={[
              {
                id: "sample",
                label: "Sample",
                models: [{ id: "sample-model", label: "Sample model" }],
              },
            ]}
            model={model()}
            onModelChange={model.set}
            projects={[
              {
                id: "app",
                path: "~/code/app",
                name: "app",
                ...projectDetail("feature/example", "2h"),
              },
            ]}
            project={project()}
            onProjectChange={project.set}
          >
            <NewConversationComposer
              value={draft()}
              onValueChange={draft.set}
              onSubmit={(value) => {
                void Storage.setItem("fixture-submission", JSON.stringify(value));
              }}
              status="ready"
              suggestions={[{ id: "readme", label: "README.md", trigger: "@" }]}
            />
          </NewConversation>
        </If>
        <If when={page() === "images"}>
          <SessionView
            items={imagesDemoItems}
            media={(blob) => {
              if (blob === "image/demo/user-sent") return { src: demoBlue, status: "done" };
              if (blob === "image/demo/user-failed") return { status: "error", error: "too-large" };
              if (blob === "image/demo/folded-before") return { src: demoTeal, status: "done" };
              if (blob === "image/demo/folded-after") return { src: demoAmber, status: "done" };
              if (blob === "image/demo/single") return { src: demoViolet, status: "done" };
              if (blob === "image/demo/loading") return { status: "pending" };
              if (blob === "image/demo/failed") return demoFailedState();
              return undefined;
            }}
            onLoadMedia={(blob) => {
              void Storage.setItem("fixture-images-retry", blob);
              if (blob === "image/demo/failed")
                demoFailedState.set({ src: demoTeal, status: "done" });
            }}
            onDownloadFile={(file) => {
              void Storage.setItem("fixture-images-download", file.blob);
            }}
            requests={[]}
            running={false}
            connected
            moreHistory={false}
            loadingHistory={false}
            historyLimited={false}
            onLoadEarlier={() => {}}
          />
        </If>
        <If when={page() === "conversation"}>
          <PermissionView
            request={request}
            connected
            pending={false}
            accepted={false}
            uncertain={false}
            error=""
            onAnswer={() => {}}
          />
          <SessionView
            items={items}
            attachments={{
              [promptId]: [
                create(AttachmentSchema, {
                  blob: "file",
                  name: "notes.txt",
                  mediaType: "text/plain",
                }),
              ],
            }}
            media={{ "example-image": { src: sampleImage, status: "done" } }}
            requests={[]}
            running={false}
            connected
            moreHistory={false}
            loadingHistory={false}
            historyLimited={false}
            onLoadEarlier={() => {}}
          />
        </If>
      </View>
    </Window>
  );
});
