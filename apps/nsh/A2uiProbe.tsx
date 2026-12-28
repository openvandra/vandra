import { create } from "@bufbuild/protobuf";
import {
  AgentMessageSchema,
  type Item,
  ItemSchema,
  SessionSchema,
  SessionState,
  ShareLevel,
  ToolCallSchema,
  ToolKind,
  ToolResultSchema,
  UserMessageSchema,
} from "@vandra/app";
import { Button, Text } from "agentui/native";
import { cleanup, mount, Storage, setColorScheme, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { receipt } from "./src/a2ui/receipt.ts";
import { cardWrites, sendCardReply } from "./src/a2ui/send.ts";
import type { NativeClient } from "./src/client/client.ts";
import type { Unsent } from "./src/client/outbox.ts";
import { machine, paired } from "./src/client/resume-machines.ts";
import { toldOn } from "./src/client/told-mirror.ts";
import { localSendsFor } from "./src/local-sends.ts";
import { GuestConversation } from "./src/views/GuestConversation.tsx";
import { outboxRow } from "./src/views/outbox-row.ts";
import { SessionView } from "./src/views/SessionView.tsx";

function userItem(id: string, text: string): Item {
  return create(ItemSchema, {
    id,
    kind: { case: "user", value: create(UserMessageSchema, { text }) },
  });
}

function agentItem(id: string, text: string): Item {
  return create(ItemSchema, {
    id,
    kind: { case: "agent", value: create(AgentMessageSchema, { text }) },
  });
}

function uiToolItems(callId: string, output: string, error = false): Item[] {
  return [
    create(ItemSchema, {
      id: `call-${callId}`,
      kind: {
        case: "toolCall",
        value: create(ToolCallSchema, {
          callId,
          tool: "mcp__vandra__ui_show",
          nodeTool: "ui_show",
          title: "ui_show",
          kind: ToolKind.UNSPECIFIED,
        }),
      },
    }),
    create(ItemSchema, {
      id: `res-${callId}`,
      kind: {
        case: "toolResult",
        value: create(ToolResultSchema, { callId, output, error }),
      },
    }),
  ];
}

function makeDeployFormOutput(surfaceId = "deploy_card"): string {
  return JSON.stringify({
    text: "Choose release target:\n- Staging\n- Production\nActions: Deploy | Cancel",
    a2ui: {
      version: "1.0",
      surfaceId,
      messages: [
        {
          version: "1.0",
          createSurface: {
            surfaceId,
            catalogId: "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json",
            components: [
              { id: "root", component: "Card", child: "body" },
              {
                id: "body",
                component: "Column",
                children: ["heading", "subtitle", "target", "notes", "notify", "sep", "actions"],
              },
              { id: "heading", component: "Text", text: { "@path": "/heading" } },
              {
                id: "subtitle",
                component: "Text",
                variant: "caption",
                text: "Pick a target environment and optional release note for acme-app.",
              },
              {
                id: "target",
                component: "ChoicePicker",
                label: "Release target",
                variant: "mutuallyExclusive",
                options: [
                  { label: "Staging", value: "staging" },
                  { label: "Production", value: "production" },
                ],
                value: { "@path": "/form/target" },
              },
              {
                id: "notes",
                component: "TextField",
                label: "Release note",
                placeholder: "Short summary of changes",
                value: { "@path": "/form/note" },
              },
              {
                id: "notify",
                component: "CheckBox",
                label: "Notify release channel",
                value: { "@path": "/form/notify" },
              },
              { id: "sep", component: "Divider", axis: "horizontal" },
              {
                id: "actions",
                component: "Row",
                justify: "end",
                children: ["cancel_btn", "deploy_btn"],
              },
              { id: "cancel_lbl", component: "Text", text: "Skip for now" },
              {
                id: "cancel_btn",
                component: "Button",
                child: "cancel_lbl",
                variant: "borderless",
                action: { event: { name: "skip", userMessage: "Skip release for now" } },
              },
              { id: "deploy_lbl", component: "Text", text: "Deploy" },
              {
                id: "deploy_btn",
                component: "Button",
                child: "deploy_lbl",
                variant: "primary",
                action: {
                  event: {
                    name: "deploy",
                    context: {
                      target: { "@path": "/form/target" },
                      notify: { "@path": "/form/notify" },
                      note: { "@path": "/form/note" },
                    },
                  },
                },
              },
            ],
            dataModel: {
              heading: "Ready to release acme-app v2.4?",
              form: { target: ["staging"], notify: false, note: "" },
            },
          },
        },
      ],
    },
  });
}

function makePartialFirstOutput(): string {
  return JSON.stringify({
    text: "Loading options…",
    a2ui: {
      version: "1.0",
      surfaceId: "partial_card",
      messages: [
        { version: "1.0", createSurface: { surfaceId: "partial_card" } },
        {
          version: "1.0",
          updateDataModel: {
            surfaceId: "partial_card",
            path: "/headline",
            value: "Select database region",
          },
        },
      ],
    },
  });
}

function makePartialComponentsOutput(): string {
  return JSON.stringify({
    text: "Select database region",
    a2ui: {
      version: "1.0",
      surfaceId: "partial_card",
      messages: [
        {
          version: "1.0",
          updateComponents: {
            surfaceId: "partial_card",
            components: [
              { id: "root", component: "Column", children: ["head", "go"] },
              { id: "head", component: "Text", text: { "@path": "/headline" } },
              { id: "go_t", component: "Text", text: "Use eu-west" },
              {
                id: "go",
                component: "Button",
                child: "go_t",
                variant: "primary",
                action: { event: { name: "pick_region" } },
              },
            ],
          },
        },
      ],
    },
  });
}

function makeUnknownComponentOutput(): string {
  return JSON.stringify({
    text: "Preview unavailable",
    a2ui: {
      version: "1.0",
      surfaceId: "unknown_card",
      messages: [
        {
          version: "1.0",
          createSurface: {
            surfaceId: "unknown_card",
            components: [
              { id: "root", component: "Column", children: ["intro", "mystery", "ok"] },
              { id: "intro", component: "Text", text: "Choose backup policy" },
              { id: "mystery", component: "Video", url: "https://example.com/clip.mp4" },
              { id: "ok_t", component: "Text", text: "Daily backup" },
              {
                id: "ok",
                component: "Button",
                child: "ok_t",
                variant: "primary",
                action: { event: { name: "daily" } },
              },
            ],
          },
        },
      ],
    },
  });
}

function makeCyclicOutput(): string {
  return JSON.stringify({
    text: "Fallback question text",
    a2ui: {
      version: "1.0",
      surfaceId: "cycle_card",
      messages: [
        {
          version: "1.0",
          createSurface: {
            surfaceId: "cycle_card",
            components: [
              { id: "root", component: "Card", child: "loop" },
              { id: "loop", component: "Card", child: "root" },
            ],
          },
        },
      ],
    },
  });
}

function makeOversizedOutput(): string {
  return JSON.stringify({
    text: "Oversized fallback",
    a2ui: {
      version: "1.0",
      surfaceId: "big_card",
      messages: [
        {
          version: "1.0",
          createSurface: {
            surfaceId: "big_card",
            dataModel: { pad: "x".repeat(36 * 1024) },
          },
        },
      ],
    },
  });
}

function dataOutput(kind: string, large = false) {
  const surfaceId = large ? (kind === "table" ? "probe-1" : "probe-2") : "report";
  const labels = large
    ? Array.from({ length: 64 }, (_, i) => `Period ${i + 1}`)
    : ["Jan", "Feb", "Mar", "Apr", "May", "Jun"];
  const rows = [
    ["North", "12,480", "98.6%", "+4.8%", "On track"],
    ["East", "9,710", "96.4%", "+2.1%", "On track"],
    ["South", "8,206", "94.3%", "−1.2%", "Review"],
    ["West", "6,542", "97.8%", "+3.5%", "On track"],
    ["Central", "5,304", "95.1%", "−0.6%", "Review"],
  ];
  const body =
    kind === "table"
      ? {
          component: "Table",
          title: "Regional delivery report",
          columns: large
            ? ["Route", "Q1", "Q2", "Q3", "Q4", "Annual total"]
            : ["Area", "Orders", "On time", "Trend", "Status"],
          rows: large
            ? Array.from({ length: 40 }, (_, i) => [
                `Distribution route ${i + 1}`,
                i + 11,
                i + 15,
                i + 21,
                i + 23,
                i * 4 + 70,
              ])
            : rows,
        }
      : {
          component: "Chart",
          title: kind === "line" ? "Monthly active teams" : "Net change in orders",
          kind,
          labels,
          series: large
            ? ["Search", "Email", "Direct"].map((name, n) => ({
                name,
                values: labels.map((_, i) => Math.round(Math.sin((i + n) * 0.4) * 500)),
              }))
            : [
                {
                  name: "North",
                  values: kind === "line" ? [25, 42, 39, 63, 58, 84] : [12, 18, null, 14, 22, 31],
                },
                {
                  name: "South",
                  values: kind === "line" ? [18, 27, 34, 29, 46, 54] : [-0.1, 9, 12, 17, -0.05, 24],
                },
              ],
        };
  const text = "Text-only report";
  return JSON.stringify({
    text,
    a2ui: {
      version: "1.0",
      surfaceId,
      messages: [
        {
          version: "1.0",
          createSurface: { surfaceId, components: [{ id: "root", component: "Text", text }] },
        },
      ],
      catalogMessages: [
        {
          version: "1.0",
          createSurface: {
            surfaceId,
            catalogId: "urn:agentui:data:1",
            components: [{ id: "root", ...body }],
          },
        },
      ],
    },
  });
}

const session = create(SessionSchema, {
  id: "sess-a2ui-probe",
  title: "Release verification",
  agent: "claude",
  cwd: "/code/acme-app",
  state: SessionState.IDLE,
});

mount(() => {
  const scenario = signal("");
  const counts = { parses: 0, renders: [] as string[] };
  let tick = 0;
  const metrics = {
    onParse: () => counts.parses++,
    onRender: (id: string) => counts.renders.push(id),
  };
  const items = signal<Item[]>([]);
  const sent = signal<string[]>([]);
  const online = signal(true);
  const pings = signal(0);
  const ready = signal(false);
  const away = signal(false);
  const pending = signal<Unsent[]>([]);
  const queued = signal<{ text: string; sentId: string }[]>([]);

  const active = signal<NativeClient>();
  let release: (() => void) | undefined;
  let stop: (() => void) | undefined;
  cleanup(() => stop?.());
  const writes = () => {
    const client = active();
    if (!client) return pending();
    const { networkId, nodeId } = client.snapshot;
    return cardWrites(pending(), localSendsFor(client).forScope(networkId, nodeId, session.id));
  };
  const startUpload = async () => {
    const { client, cluster } = await paired([machine(53, { [session.id]: session.title })]);
    client.open(session.id);
    const node = client.network!.activeNode()!;
    let started!: () => void;
    const uploading = new Promise<void>((r) => {
      started = r;
    });
    const held = new Promise<void>((r) => {
      release = r;
    });
    Object.assign(node.remote, {
      writeBlob: async () => {
        started();
        await held;
        await Storage.setItem("released", "yes");
        throw new Error("Upload stopped");
      },
    });
    const unwatch = client.watch((snapshot) => pending.set([...snapshot.unsent]));
    const { setItem } = Storage;
    let fail = true;
    Object.assign(Storage, {
      setItem: async (k: string, v: string) => {
        if (fail && k.startsWith("outbox:")) {
          fail = false;
          await setItem("refused", "yes");
          throw new Error("Not enough storage");
        }
        return setItem(k, v);
      },
    });
    const { networkId: network, nodeId } = client.snapshot;
    localSendsFor(client).enqueue({
      network,
      node: nodeId,
      session: session.id,
      text: "Upload",
      parts: [{ text: "Upload" }],
      files: [new File(["a"], "upload.txt")],
      attachments: new Map(),
      steer: false,
      talk: false,
      send: (m, owns) =>
        client.sendTo(m.session, m.text, m.files, false, m.node, undefined, m.id, owns),
    });
    stop = () => {
      unwatch();
      Object.assign(Storage, { setItem });
      release?.();
      void client.close();
      cluster.restore();
    };
    await uploading;
    await toldOn();
    active.set(client);
  };

  const recordStats = () => {
    void Storage.setItem(
      "a2ui-stats",
      JSON.stringify({
        scenario: scenario(),
        sent: sent(),
        online: online(),
        pings: pings(),
      }),
    );
  };

  void Storage.getItem("scheme").then((scheme) => {
    if (scheme === "light" || scheme === "dark") setColorScheme(scheme);
  });

  void Storage.getItem("scenario").then(async (raw) => {
    const name = raw || "normal";
    scenario.set(name);
    if (name === "upload") await startUpload();
    if (name.startsWith("outbox-")) {
      const mode = name.slice(7);
      const row: Unsent = {
        id: "saved",
        cardReply: true,
        session: session.id,
        text: "Selected: My reply",
        sentId: receipt("call-c1:deploy_card"),
        status: mode === "stale" ? "stale" : mode === "uncertain" ? "uncertain" : "rejected",
        error: "Check delivery",
      };
      pending.set(
        mode === "two"
          ? [
              row,
              {
                ...row,
                id: "other",
                text: "Selected: Another write",
                sentId: receipt("call-c1:deploy_card"),
              },
            ]
          : [row],
      );
    }
    if (
      name.startsWith("layout-") ||
      name === "long-action" ||
      name === "long-list" ||
      name === "tall" ||
      name === "labels" ||
      name === "invalid-merge"
    ) {
      const form = JSON.parse(makeDeployFormOutput());
      const body = form.a2ui.messages[0].createSurface;
      const find = (id: string) => body.components.find((c: { id: string }) => c.id === id);
      const extra: Item[] = [];
      if (name.startsWith("layout-")) {
        const layout = name.slice(7);
        const columns = layout === "c";
        find("body").children = ["heading", "subtitle", "sep", "footer"];
        find("subtitle").text = columns
          ? "Choose where to publish the release."
          : "The build passed all checks. Choose the next step.";
        find("cancel_lbl").text = columns ? "Preview" : "Cancel";
        find("deploy_lbl").text = columns ? "Publish" : "Deploy";
        body.components.push({
          id: "hint",
          component: "Text",
          text: columns ? "Test" : "Ready",
          variant: "caption",
        });
        if (layout === "a") {
          body.components.push({
            id: "footer",
            component: "Row",
            align: "center",
            justify: "spaceBetween",
            children: ["hint", "actions"],
          });
        } else if (columns) {
          body.components.push(
            { id: "footer", component: "Row", children: ["first", "second"] },
            { id: "first", component: "Column", children: ["hint", "cancel_btn"] },
            { id: "second", component: "Column", children: ["live", "deploy_btn"] },
            { id: "live", component: "Text", text: "Live", variant: "caption" },
          );
        } else {
          body.components.push({
            id: "footer",
            component: "Column",
            align: layout === "b" ? "end" : layout,
            children: ["actions"],
          });
        }
      } else if (name === "long-list") {
        const buttons = Array.from({ length: 20 }, (_, i) => `choice-${i}`);
        find("body").children = ["heading", "actions"];
        find("actions").children = buttons;
        for (const [index, id] of buttons.entries()) {
          body.components.push(
            {
              id,
              component: "Button",
              child: `label-${id}`,
              action: { event: { name: "select" } },
            },
            {
              id: `label-${id}`,
              component: "Text",
              text: `Review release ${index + 1} and publish this version to production`,
            },
          );
        }
      } else if (name === "long-action") {
        find("body").children = ["heading", "subtitle", "normal", "wide"];
        body.components.push(
          { id: "normal", component: "Column", align: "end", children: ["cancel_btn"] },
          { id: "wide", component: "Column", align: "end", children: ["deploy_btn"] },
        );
        find("cancel_lbl").text = "\u00a0  Skip for now   \u00a0";
        find("deploy_lbl").text =
          "\u00a0  Deploy to Staging\r\n\t\u200b\u00a0\u00a0 and run the complete release checklist  \u00a0";
      } else if (name === "tall") {
        const ids = Array.from({ length: 36 }, (_, i) => "step" + i);
        body.components.push(
          ...ids.map((id, i) => ({
            id,
            component: "Text",
            text: `Release check ${i + 1} · Review the build and test results before continuing.`,
          })),
          { id: "inner", component: "Card", child: "last" },
          { id: "last", component: "Column", children: ["question", "actions"] },
          { id: "question", component: "Text", text: "Allow this command?" },
        );
        find("body").children = ["heading", ...ids, "inner"];
        find("deploy_lbl").text = "Approve";
        find("cancel_lbl").text = "Deny";
      } else if (name === "labels") {
        find("target").options.push({ value: "opaque" }, { value: "blank", label: "  " });
      } else {
        const update = (id: string, command: unknown) =>
          uiToolItems(
            id,
            JSON.stringify({
              a2ui: {
                surfaceId: "deploy_card",
                messages: [{ version: "1.0", ...(command as object) }],
              },
            }),
          );
        extra.push(
          ...update("bad", {
            updateComponents: {
              surfaceId: "deploy_card",
              components: [{ id: "heading", component: "Card", child: "body" }],
            },
          }),
          ...update("valid", {
            updateDataModel: {
              surfaceId: "deploy_card",
              path: "/form/target",
              value: ["production"],
            },
          }),
        );
      }
      items.set([
        userItem("form", "Review these choices."),
        ...uiToolItems("c1", JSON.stringify(form)),
        ...extra,
      ]);
    }
    if (name === "outbox-remote")
      queued.set([{ text: "Selected: Other device", sentId: receipt("call-c1:deploy_card") }]);

    if (name === "prefilled" || name === "unmatched" || name === "filter" || name === "controls") {
      const card = JSON.parse(makeDeployFormOutput());
      const form = card.a2ui.messages[0].createSurface;
      const find = (id: string) => form.components.find((c: { id: string }) => c.id === id);
      const event = find("deploy_btn").action.event;
      event.userMessage = "do not send";
      event.context.hidden = { "@path": "/form/private" };
      event.context.literal = "unrelated";
      form.dataModel.form.private = "invisible";
      form.components.push({
        id: "buried",
        component: "TextField",
        label: "Hidden",
        value: { "@path": "/form/private" },
      });
      if (name === "prefilled") form.dataModel.form.note = "An unsent draft";
      if (name === "unmatched") form.dataModel.form.target = ["unlisted-id"];
      if (name === "filter") find("target").filterable = true;
      if (name === "controls") {
        find("target").displayStyle = "dropdown";
        find("notify").variant = "switch";
        form.dataModel.form.notify = true;
      }
      items.set([
        userItem("form", "Prepare the release."),
        ...uiToolItems("c1", JSON.stringify(card)),
      ]);
    } else if (name === "limit") {
      const context = Object.fromEntries(
        Array.from({ length: 120 }, (_, i) => [String(i), { "@path": "/note" }]),
      );
      const createSurface = {
        surfaceId: "notes",
        dataModel: { note: "a".repeat(1100) },
        components: [
          { id: "root", component: "Column", children: ["intro", "field", "go"] },
          { id: "intro", component: "Text", text: "Review the release notes" },
          {
            id: "field",
            component: "TextField",
            variant: "shortText",
            label: "Notes",
            value: { "@path": "/note" },
          },
          { id: "label", component: "Text", text: "Submit notes" },
          {
            id: "go",
            component: "Button",
            child: "label",
            action: { event: { name: "submit", context } },
          },
        ],
      };
      items.set([
        userItem("note", "Prepare a release summary."),
        ...uiToolItems(
          "notes",
          JSON.stringify({
            a2ui: { surfaceId: "notes", messages: [{ version: "1.0", createSurface }] },
          }),
        ),
      ]);
    } else if (name === "update" || name === "answered") {
      const changed = uiToolItems(
        "excess",
        JSON.stringify({
          a2ui: {
            surfaceId: "deploy_card",
            messages: [
              {
                version: "1.0",
                updateDataModel: {
                  surfaceId: "deploy_card",
                  path: "/more",
                  value: "x".repeat(32200),
                },
              },
            ],
          },
        }),
      );
      items.set([
        userItem("release", "Prepare the acme-app v2.4 release."),
        ...uiToolItems("c1", makeDeployFormOutput()),
        ...(name === "update" ? changed : []),
      ]);
    }
    if (
      pending().length ||
      name === "pending" ||
      name === "rejected" ||
      name === "uncertain" ||
      name === "normal" ||
      name === "upload" ||
      name === "queue" ||
      name === "duplicate" ||
      name === "hang" ||
      name === "guest-view"
    ) {
      items.set([
        userItem("u1", "Can we prepare the acme-app v2.4 release?"),
        ...uiToolItems("c1", makeDeployFormOutput()),
        agentItem("a1", "Choose the target environment and any release note above."),
      ]);
    } else if (["table", "line", "bar"].includes(name)) {
      items.set([
        userItem("u", "Show the latest operations report."),
        ...uiToolItems("report", dataOutput(name)),
      ]);
    } else if (name === "many") {
      items.set([
        ...Array.from({ length: 20 }, (_, i) => {
          const id = `choice-${i}`;
          const data = {
            surfaceId: id,
            components: [
              {
                id: "root",
                component: "Button",
                child: "label",
                action: { event: { name: "pick" } },
              },
              { id: "label", component: "Text", text: `Option ${i}` },
            ],
          };
          return [
            userItem(`user-${i}`, `Question ${i}`),
            ...uiToolItems(
              id,
              JSON.stringify({
                a2ui: { surfaceId: id, messages: [{ version: "1.0", createSurface: data }] },
              }),
            ),
          ];
        }).flat(),
        userItem("tail", "Stream"),
        agentItem("live", "Working"),
      ]);
    } else if (name === "performance") {
      items.set(
        uiToolItems(
          "start",
          JSON.stringify({
            text: "Ready",
            a2ui: {
              surfaceId: "probe-0",
              messages: [
                {
                  version: "1.0",
                  createSurface: {
                    surfaceId: "probe-0",
                    components: [{ id: "root", component: "Text", text: "Ready" }],
                  },
                },
              ],
            },
          }),
        ),
      );
    } else if (name === "offline-retry") {
      online.set(false);
      items.set([
        userItem("u1", "Prepare the acme-app v2.4 release."),
        ...uiToolItems("c1", makeDeployFormOutput()),
      ]);
    } else if (name === "partial") {
      items.set([
        userItem("u1", "Provision the database."),
        ...uiToolItems("c1", makePartialFirstOutput()),
      ]);
    } else if (name === "unknown") {
      items.set([
        userItem("u1", "Configure backups."),
        ...uiToolItems("c1", makeUnknownComponentOutput()),
        agentItem("a1", "Conversation continues normally below."),
      ]);
    } else if (name === "bad-json") {
      items.set([
        userItem("u1", "Show options."),
        ...uiToolItems("c1", "{not valid json"),
        agentItem("a1", "Following message still renders cleanly."),
      ]);
    } else if (name === "cycle-oversized") {
      items.set([
        userItem("u1", "Check limits."),
        ...uiToolItems("c1", makeCyclicOutput()),
        ...uiToolItems("c2", makeOversizedOutput()),
        agentItem("a1", "Transcript remains healthy."),
      ]);
    } else if (name === "reopen-answered") {
      items.set([
        userItem("u1", "Prepare the acme-app v2.4 release."),
        ...uiToolItems("c1", makeDeployFormOutput()),
        userItem("u2", "Selected: Deploy (target: Production; notify: Yes; note: Smoke passed)"),
        agentItem("a2", "Starting Production deployment now."),
      ]);
    }
    ready.set(true);
    recordStats();
    void Storage.setItem("ready", "yes");
  });

  const handleReply = async (text: string, sentId = "") => {
    if (scenario() === "queue") queued.set([{ text, sentId }]);
    const mode = scenario();
    // Retain the actual submitted text and receipt across a view remount.
    if (mode === "pending" || mode === "rejected" || mode === "uncertain") {
      pending.set([
        {
          id: "held",
          cardReply: true,
          session: session.id,
          text,
          status: mode,
          sentId,
          error: mode === "rejected" ? "Message rejected" : "",
        },
      ]);
      sent.set([...sent(), text]);
      recordStats();
      return new Promise<void>(() => {});
    }
    if (mode === "hang") {
      sent.set([...sent(), text]);
      recordStats();
      return new Promise<void>(() => {});
    }
    if (!online()) {
      throw new Error("Node is disconnected");
    }
    sent.set([...sent(), text]);
    recordStats();
  };

  return (
    <Window id="a2ui-probe" title="A2UI Probe">
      <View class="flex-1 min-h-0 bg-background">
        <View class="flex-row items-center gap-2 px-3 py-2 border-b border-border">
          <Button
            testID="probe-ping"
            size="xs"
            variant="outline"
            onPress={() => {
              pings.set(pings() + 1);
              recordStats();
            }}
          >
            {`Ping ${pings()}`}
          </Button>
          <If when={scenario() === "many"}>
            <Button
              testID="stream"
              onPress={() =>
                items.set([...items().slice(0, -1), agentItem("live", `Part ${++tick}`)])
              }
            >
              Stream
            </Button>
            <Button
              testID="sample"
              onPress={() => {
                void Storage.setItem("counts", JSON.stringify({ ...counts, tick }));
                counts.parses = 0;
                counts.renders.length = 0;
              }}
            >
              Sample
            </Button>
          </If>
          <If when={scenario() === "performance"}>
            <Button
              testID="measure-table"
              onPress={() => items.set(uiToolItems("table", dataOutput("table", true)))}
            >
              Table
            </Button>
            <Button
              testID="measure-chart"
              onPress={() => items.set(uiToolItems("line", dataOutput("line", true)))}
            >
              Chart
            </Button>
          </If>
          <If when={Boolean(active())}>
            <Button testID="release-upload" onPress={() => release?.()}>
              Finish upload
            </Button>
            <Button
              testID="open-page"
              onPress={() => {
                active()!.open(away() ? session.id : "");
                away.set(!away());
              }}
            >
              Switch
            </Button>
          </If>
          <If when={!active() && pending().length > 0}>
            <Button testID="remount" onPress={() => away.set(!away())}>
              Switch
            </Button>
          </If>
          <If when={scenario() === "queue"}>
            <Button
              testID="remote"
              onPress={() =>
                queued.set([
                  { text: "First", sentId: "" },
                  { text: "Selected: Production", sentId: "" },
                ])
              }
            >
              Queue
            </Button>
            <Button testID="cancel" onPress={() => queued.set([])}>
              Remove
            </Button>
          </If>
          <If when={scenario() === "partial"}>
            <Button
              testID="probe-finish-partial"
              size="xs"
              variant="outline"
              onPress={() => {
                items.set([...items(), ...uiToolItems("c2", makePartialComponentsOutput())]);
              }}
            >
              Deliver components
            </Button>
          </If>
          <If when={scenario() === "offline-retry"}>
            <Button
              testID="probe-reconnect"
              size="xs"
              variant="outline"
              onPress={() => {
                online.set(true);
                recordStats();
              }}
            >
              Reconnect
            </Button>
          </If>
          <Text size="xs" tone="muted" testID="probe-sent-count">
            {`Sent: ${sent().length}`}
          </Text>
        </View>
        <If when={away()}>
          <Text>Away</Text>
        </If>
        <If when={ready() && !away()}>
          <If
            when={scenario() === "guest-view"}
            else={
              <SessionView
                items={items()}
                session={session}
                requests={[]}
                running={false}
                connected={online()}
                moreHistory={false}
                loadingHistory={false}
                historyLimited={false}
                onLoadEarlier={() => false}
                a2uiMetrics={metrics}
                a2uiQueue={queued()}
                onA2uiReply={(text, id, replace, waiting) =>
                  active()
                    ? sendCardReply(active()!, active()!.snapshot, text, id, replace, waiting)
                    : handleReply(text, id)
                }
                a2uiOutbox={writes()}
                pendingMessages={writes().map((row) =>
                  outboxRow(row, {
                    check: () => pings.set(pings() + 1),
                    dismiss: () => pending.set(pending().filter((other) => other.id !== row.id)),
                  }),
                )}
                onDismissA2ui={async (id) => {
                  const client = active();
                  if (!client) pending.set([]);
                  else if (!localSendsFor(client).dismiss(id))
                    await client.dismissMessage(id, client.snapshot.nodeId);
                }}
              />
            }
          >
            <GuestConversation
              title="Shared release check"
              sharer="sam"
              level={ShareLevel.VIEW}
              expiresMs={0n}
              state="connected"
              session={{
                items: items(),
                session,
                requests: [],
                running: false,
                connected: online(),
                moreHistory: false,
                loadingHistory: false,
                historyLimited: false,
                onLoadEarlier: () => false,
              }}
            />
          </If>
        </If>
      </View>
    </Window>
  );
});
