import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  ItemSchema,
  OptionKind,
  type Request,
  RequestSchema,
  SessionSchema,
  SessionState,
  ShareLevel,
  ToolKind,
} from "@vandra/app";
import { AgentApp, AgentAppHeader } from "agentui/native";
import { computed, keymap, mount, Storage, setColorScheme, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { Conversation } from "./src/Conversation.tsx";
import { NativeClient } from "./src/client/client.ts";
import { Drafts } from "./src/client/drafts.ts";
import { languagePreference } from "./src/language.ts";
import { GuestConversation } from "./src/views/GuestConversation.tsx";
import { PermissionView } from "./src/views/PermissionView.tsx";
import { QuestionsView } from "./src/views/QuestionsView.tsx";

const SESSION_KEY = "sample";

const LONG_DETAIL = [
  "Run the synthetic release verification script across every workspace package before tagging.",
  "",
  "```sh",
  `echo "wide-command-line-${"segment-".repeat(28)}end"`,
  ...Array.from({ length: 8 }, (_, i) => `echo "prepare step ${i + 1}"`),
  "```",
  "",
  ...Array.from(
    { length: 30 },
    (_, i) => `- Step ${i + 1}: verify synthetic workspace package ${i + 1} before release.`,
  ),
  "",
  "Final note: confirm the output above before allowing execution.",
].join("\n");

const LONG_INPUT = JSON.stringify({
  command: Array.from(
    { length: 16 },
    (_, i) => `acme-check --step=${i + 1} ~/code/app/pkg-${i + 1}`,
  ).join(" && "),
  cwd: "~/code/app",
  tail: "LAST_INPUT_LINE",
});

const GUEST_QUESTION_REQUEST = create(RequestSchema, {
  id: "req-guest-question",
  sessionId: SESSION_KEY,
  kind: {
    case: "questions",
    value: {
      questions: [
        {
          id: "format",
          text: "Which output format should be used?",
          other: true,
          choices: [{ label: "Summary" }, { label: "Details" }],
        },
      ],
    },
  },
});

const GUEST_SECOND_QUESTION_REQUEST = create(RequestSchema, {
  id: "req-guest-question-2",
  sessionId: SESSION_KEY,
  kind: {
    case: "questions",
    value: {
      questions: [
        {
          id: "note",
          text: "Add a release note",
          other: true,
          choices: [],
        },
      ],
    },
  },
});

const GUEST_EXTRA_REQUEST = create(RequestSchema, {
  id: "req-guest-extra",
  sessionId: SESSION_KEY,
  kind: {
    case: "permission",
    value: {
      tool: "shell",
      title: "Run follow-up check",
      detail: "Secondary request arriving while typing.",
      options: [
        { id: "allow-extra", label: "Allow extra", kind: OptionKind.ALLOW_ONCE },
        { id: "deny-extra", label: "Deny extra", kind: OptionKind.REJECT },
      ],
    },
  },
});

function makeRequests(mode: string, guestExtra: boolean): Request[] {
  switch (mode) {
    case "long-permission":
    case "guest-long-permission":
      return [
        create(RequestSchema, {
          id: "req-long-perm",
          sessionId: SESSION_KEY,
          kind: {
            case: "permission",
            value: {
              tool: "shell",
              title: "Run multi-step release verification script",
              detail: LONG_DETAIL,
              input: LONG_INPUT,
              options: [
                { id: "allow-once", label: "Allow once", kind: OptionKind.ALLOW_ONCE },
                { id: "allow-session", label: "Allow for session" },
                { id: "deny", label: "Deny", kind: OptionKind.REJECT },
              ],
            },
          },
        }),
      ];
    case "guest-question-live":
      return guestExtra ? [GUEST_QUESTION_REQUEST, GUEST_EXTRA_REQUEST] : [GUEST_QUESTION_REQUEST];
    case "guest-two-questions-live":
      return guestExtra
        ? [GUEST_QUESTION_REQUEST, GUEST_SECOND_QUESTION_REQUEST]
        : [GUEST_QUESTION_REQUEST];
    case "guest-two-permissions":
      return [1, 2].map((n) =>
        create(RequestSchema, {
          id: `req-guest-two-${n}`,
          sessionId: SESSION_KEY,
          kind: {
            case: "permission",
            value: {
              tool: `shell-${n}`,
              title: `Run synthetic guest step ${n}`,
              detail: LONG_DETAIL,
              options: [
                { id: `allow-${n}`, label: `Allow ${n}`, kind: OptionKind.ALLOW_ONCE },
                { id: `deny-${n}`, label: `Deny ${n}`, kind: OptionKind.REJECT },
              ],
            },
          },
        }),
      );
    case "guest-many-permissions":
      return [1, 2, 3].map((n) =>
        create(RequestSchema, {
          id: `req-guest-${n}`,
          sessionId: SESSION_KEY,
          kind: {
            case: "permission",
            value: {
              tool: `shell-${n}`,
              title: `Run synthetic guest step ${n}`,
              detail: LONG_DETAIL,
              input: LONG_INPUT,
              options: [
                { id: `allow-${n}`, label: `Allow ${n}`, kind: OptionKind.ALLOW_ONCE },
                { id: `deny-${n}`, label: `Deny ${n}`, kind: OptionKind.REJECT },
              ],
            },
          },
        }),
      );
    case "short-permission":
      return [
        create(RequestSchema, {
          id: "req-short-perm",
          sessionId: SESSION_KEY,
          kind: {
            case: "permission",
            value: {
              tool: "shell",
              title: "Run build check",
              detail: "Verify formatting and types.",
              input: JSON.stringify({ command: "make check" }),
              options: [
                { id: "allow-once", label: "Allow once", kind: OptionKind.ALLOW_ONCE },
                { id: "deny", label: "Deny", kind: OptionKind.REJECT },
              ],
            },
          },
        }),
      ];
    case "four-options-permission":
      return [
        create(RequestSchema, {
          id: "req-four-perm",
          sessionId: SESSION_KEY,
          kind: {
            case: "permission",
            value: {
              tool: "shell",
              title: "Run build check",
              detail: "Verify formatting and types.",
              input: JSON.stringify({ command: "make check" }),
              options: [
                { id: "allow-once", label: "Allow once", kind: OptionKind.ALLOW_ONCE },
                { id: "allow-session", label: "Session" },
                { id: "allow-project", label: "Project" },
                { id: "deny", label: "Deny", kind: OptionKind.REJECT },
              ],
            },
          },
        }),
      ];
    case "long-label-options-permission":
      return [
        create(RequestSchema, {
          id: "req-long-labels",
          sessionId: SESSION_KEY,
          kind: {
            case: "permission",
            value: {
              tool: "shell",
              title: "Run command with long approval choices",
              detail: "Verify long option labels wrap cleanly inside the card.",
              options: [
                { id: "allow-once", label: "Allow once", kind: OptionKind.ALLOW_ONCE },
                {
                  id: "allow-remember",
                  label:
                    "Always allow running git status, git diff, and build verification scripts in this workspace without asking again",
                },
                {
                  id: "deny",
                  label: "Deny and tell the agent to choose a different approach",
                  kind: OptionKind.REJECT,
                },
              ],
            },
          },
        }),
      ];
    case "twenty-options-permission":
      return [
        create(RequestSchema, {
          id: "req-twenty-perm",
          sessionId: SESSION_KEY,
          kind: {
            case: "permission",
            value: {
              tool: "shell",
              title: "Choose one of twenty approval scopes",
              detail: "Select how to allow this synthetic command.",
              options: [
                { id: "opt-0", label: "Allow once", kind: OptionKind.ALLOW_ONCE },
                ...Array.from({ length: 18 }, (_, i) => ({
                  id: `opt-${i + 1}`,
                  label: `Scope option ${i + 1}`,
                })),
                { id: "opt-19", label: "Deny", kind: OptionKind.REJECT },
              ],
            },
          },
        }),
      ];
    case "many-options-permission":
      return [
        create(RequestSchema, {
          id: "req-many-perm",
          sessionId: SESSION_KEY,
          kind: {
            case: "permission",
            value: {
              tool: "shell",
              title: "Choose approval scope",
              detail: LONG_DETAIL,
              options: [
                { id: "opt-0", label: "Allow once", kind: OptionKind.ALLOW_ONCE },
                { id: "opt-1", label: "Allow this command for session" },
                { id: "opt-2", label: "Allow shell reads for session" },
                { id: "opt-3", label: "Allow workspace scripts" },
                { id: "opt-4", label: "Allow in ~/code/app only" },
                { id: "opt-5", label: "Allow without network" },
                { id: "opt-6", label: "Reject and keep running" },
                { id: "opt-7", label: "Deny", kind: OptionKind.REJECT },
              ],
            },
          },
        }),
      ];
    case "long-title-permission":
      return [
        create(RequestSchema, {
          id: "req-long-title",
          sessionId: SESSION_KEY,
          kind: {
            case: "permission",
            value: {
              tool: "synthetic workspace release verification command across every repository package ".repeat(
                3,
              ),
              title: "Review the multi-line command title and body.",
              detail: LONG_DETAIL,
              input: LONG_INPUT,
              options: [
                { id: "allow-once", label: "Allow once", kind: OptionKind.ALLOW_ONCE },
                { id: "allow-session", label: "Allow for session" },
                { id: "deny", label: "Deny", kind: OptionKind.REJECT },
              ],
            },
          },
        }),
      ];
    case "long-question":
      return [
        create(RequestSchema, {
          id: "req-long-question",
          sessionId: SESSION_KEY,
          kind: {
            case: "questions",
            value: {
              questions: [
                {
                  id: "pick",
                  header: "Deployment target",
                  text: "Which synthetic environment should receive the release?",
                  other: true,
                  choices: Array.from({ length: 16 }, (_, i) => ({
                    label: `Option ${i + 1}`,
                    description: `Deploy to synthetic cluster region ${i + 1} with canary checks.`,
                  })),
                },
              ],
            },
          },
        }),
      ];
    case "short-question":
      return [
        create(RequestSchema, {
          id: "req-short-question",
          sessionId: SESSION_KEY,
          kind: {
            case: "questions",
            value: {
              questions: [
                {
                  id: "format",
                  text: "Which output format should be used?",
                  choices: [{ label: "Summary" }, { label: "Details" }],
                },
              ],
            },
          },
        }),
      ];
    case "multi-question":
      return [
        create(RequestSchema, {
          id: "req-multi-question",
          sessionId: SESSION_KEY,
          kind: {
            case: "questions",
            value: {
              questions: [
                {
                  id: "format",
                  text: "Which output format should be used?",
                  choices: [{ label: "Summary" }, { label: "Details" }],
                },
                {
                  id: "scope",
                  text: "Which scope should be checked?",
                  choices: [{ label: "Workspace" }, { label: "Changed" }],
                },
              ],
            },
          },
        }),
      ];
    case "secret-short":
      return [
        create(RequestSchema, {
          id: "req-secret-short",
          sessionId: SESSION_KEY,
          kind: {
            case: "secret",
            value: {
              label: "Synthetic token",
              reason: "To verify the sample release.",
              fields: [{ name: "token", label: "Token" }],
            },
          },
        }),
      ];
    default:
      return [];
  }
}

mount(() => {
  languagePreference.set("en");
  const mode = signal("");
  const guestExtra = signal(false);
  const guestHeight = signal<number | undefined>(undefined);
  const guestOffline = signal(false);
  keymap.bind(
    {
      "mod+shift+2": () => guestExtra.set(true),
      "mod+shift+1": () => guestExtra.set(false),
      "mod+shift+3": () => guestHeight.set(90),
      "mod+shift+4": () => guestHeight.set(undefined),
      "mod+shift+5": () => {
        guestHeight.set(140);
        guestOffline.set(true);
      },
    },
    { when: "always", overFocused: true },
  );
  const client = new NativeClient(
    undefined,
    new Drafts({ read: async () => null, write: async () => {} }),
  );
  client.answer = async (_id, option) => {
    await Storage.setItem("answered", option);
  };
  client.answerQuestions = async (_id, answers) => {
    await Storage.setItem("answered", JSON.stringify(answers));
  };
  client.answerSecret = async (_id, values) => {
    await Storage.setItem("answered", JSON.stringify(values));
  };
  queueMicrotask(async () => {
    setColorScheme((await Storage.getItem("scheme")) === "dark" ? "dark" : "light");
    mode.set((await Storage.getItem("mode")) ?? "long-permission");
  });

  const items = [
    create(ItemSchema, {
      id: "u1",
      kind: { case: "user", value: { text: "Check the workspace before releasing." } },
    }),
    create(ItemSchema, {
      id: "c1",
      kind: {
        case: "toolCall",
        value: {
          callId: "c1",
          tool: "shell",
          kind: ToolKind.EXECUTE,
          title: "List workspace packages",
          input: JSON.stringify({ command: "ls ~/code/app" }),
        },
      },
    }),
    create(ItemSchema, {
      id: "r1",
      kind: { case: "toolResult", value: { callId: "c1", output: "app\ncli\nweb" } },
    }),
    create(ItemSchema, {
      id: "a1",
      kind: {
        case: "agent",
        value: { text: "I prepared the verification script and need approval to run it." },
      },
    }),
  ];

  const activeRequests = computed(() => makeRequests(mode(), guestExtra()));
  const snapshot = computed(() => ({
    ...client.snapshot,
    connected: true,
    sessionsReady: true,
    agents: [create(AgentSchema, { id: "agent", name: "Example" })],
    selected: SESSION_KEY,
    sessions: [
      create(SessionSchema, {
        id: SESSION_KEY,
        agent: "agent",
        state: SessionState.RUNNING,
      }),
    ],
    items,
    requests: activeRequests(),
  }));

  return (
    <Window id="permission-scroll" title="Permission scroll">
      <If when={Boolean(mode())}>
        <AgentApp titlebar={false}>
          <AgentAppHeader title="Sample conversation" />
          <If
            when={mode().startsWith("guest-")}
            else={<Conversation client={client} snapshot={snapshot()} />}
          >
            <View
              class={guestHeight() === undefined ? "flex-1 min-h-0" : "shrink-0"}
              style={guestHeight() === undefined ? {} : { height: guestHeight() }}
            >
              <GuestConversation
                title="Shared project"
                sharer="sam"
                level={ShareLevel.APPROVE}
                expiresMs={0n}
                state={guestOffline() ? "offline" : "connected"}
                session={{
                  items,
                  requests: activeRequests(),
                  running: true,
                  connected: true,
                  moreHistory: false,
                  loadingHistory: false,
                  historyLimited: false,
                  onLoadEarlier: () => {},
                }}
                requestCount={activeRequests().length}
                request={
                  <>
                    <Each
                      of={activeRequests().filter((req) => req.kind.case === "questions")}
                      key={(req) => req.id}
                    >
                      {(req) => (
                        <QuestionsView
                          request={req()}
                          connected
                          pending={false}
                          accepted={false}
                          uncertain={false}
                          error=""
                          onAnswer={(answers) =>
                            void Storage.setItem("answered", JSON.stringify(answers))
                          }
                        />
                      )}
                    </Each>
                    <Each
                      of={activeRequests().filter((req) => req.kind.case !== "questions")}
                      key={(req) => req.id}
                    >
                      {(req) => (
                        <PermissionView
                          request={req()}
                          connected
                          pending={false}
                          accepted={false}
                          uncertain={false}
                          error=""
                          onAnswer={(option) => void Storage.setItem("answered", option)}
                        />
                      )}
                    </Each>
                  </>
                }
                composer={<View testID="guest-composer-stub" class="h-12" />}
              />
            </View>
          </If>
        </AgentApp>
      </If>
    </Window>
  );
});
