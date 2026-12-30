import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { type Remote, State } from "@openvandra/keywire/state";
import {
  ItemSchema,
  SendMessageSchema,
  SharedSchema,
  SharedSessionSchema,
  ShareLevel,
} from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { receipt } from "./src/a2ui/receipt.ts";
import { createBlackholeRemote } from "./src/client/blackhole-remote.ts";
import { NativeGuest } from "./src/client/guest.ts";
import { Guest } from "./src/Guest.tsx";
import { isLanguage, languagePreference } from "./src/language.ts";
import { shareId } from "./src/shared/guestModel.ts";

const card = () => {
  const surfaceId = "east";
  const output = JSON.stringify({
    a2ui: {
      surfaceId,
      messages: [
        {
          version: "1.0",
          createSurface: {
            surfaceId,
            dataModel: { note: "" },
            components: [
              { id: "root", component: "Column", children: ["note", "submit"] },
              { id: "note", component: "TextField", label: "Draft", value: { "@path": "/note" } },
              {
                id: "submit",
                component: "Button",
                child: "label",
                action: { event: { name: "pick" } },
              },
              { id: "label", component: "Text", text: "Confirm" },
            ],
          },
        },
      ],
    },
  });
  return [
    create(ItemSchema, {
      id: surfaceId,
      kind: {
        case: "toolCall",
        value: { tool: "ui_show", nodeTool: "ui_show", callId: surfaceId },
      },
    }),
    create(ItemSchema, {
      id: "result",
      kind: { case: "toolResult", value: { callId: surfaceId, output } },
    }),
  ];
};

mount(() => {
  const page = signal<NativeGuest>();
  cleanup(() => page()?.close());
  void (async () => {
    const role = await Storage.getItem("role");
    const locale = await Storage.getItem("locale");
    languagePreference.set(isLanguage(locale) ? locale : "en");
    const level =
      role === "manage"
        ? ShareLevel.MANAGE
        : role === "view"
          ? ShareLevel.VIEW
          : ShareLevel.MESSAGE;
    const shared = create(SharedSchema, {
      id: new Uint8Array([8]),
      reach: {},
      grant: { session: "build", level },
    });
    const view = create(SharedSessionSchema, { title: "Shared choices", level });
    const wire = createBlackholeRemote({
      collections: {
        [`share/${shareId(shared.id)}`]: [
          { id: "session", data: toBinary(SharedSessionSchema, view) },
        ],
      },
      allow: ["session.send"],
      answer: async (_, data) => {
        await Storage.setItem("sent", fromBinary(SendMessageSchema, data).text);
        return new Uint8Array();
      },
    });
    wire.remote.log = (_, observer) => {
      const messages = [
        create(ItemSchema, { id: "ask", kind: { case: "user", value: { text: "Choose" } } }),
        ...card(),
      ];
      if (role === "view")
        messages.push(
          create(ItemSchema, {
            id: "reply",
            kind: { case: "user", value: { text: "Selected: Confirm" } },
          }),
        );
      observer.reset?.(0n, new Uint8Array([5]));
      observer.entries(
        0n,
        messages.map((item) => toBinary(ItemSchema, item)),
        true,
      );
      return { close() {} } as ReturnType<Remote["log"]>;
    };
    const original = State.open;
    State.open = (async () =>
      ({ guest: () => wire.remote, close: async () => {} }) as never) as typeof State.open;
    try {
      page.set(
        new NativeGuest(shared, {
          keypair: { publicKey: new Uint8Array(32) } as never,
          network: role === "anonymous" ? undefined : new Uint8Array([2]),
        }),
      );
    } finally {
      State.open = original;
    }
  })();
  const attempt = async () => {
    const cardKey = "east:east";
    const stale = { cardKey, sentId: receipt(cardKey), sendTimeoutMs: 1000 };
    try {
      await page()!.send("Selected: Confirm", false, [], [], stale);
      await Storage.setItem("attempt", "accepted");
    } catch (error) {
      await Storage.setItem("attempt", String(error));
    }
  };
  return (
    <Window id="cards" title="Shared choices">
      <View class="flex-1">
        <Button testID="attempt" onPress={() => void attempt()}>
          Try previous action
        </Button>
        <If when={page()}>
          <Guest guest={page()!} onBack={() => {}} />
        </If>
      </View>
    </Window>
  );
});
