import "./src/runtime/message-channel.ts";
import { create, toBinary } from "@bufbuild/protobuf";
import { KeywireError } from "@openvandra/keywire";
import { State } from "@openvandra/keywire/state";
import {
  AgentSchema,
  ItemSchema,
  SessionSchema,
  SessionState,
  SharedSchema,
  ShareLevel,
} from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, Storage, View } from "nsh";
import { NativeClient, type Snapshot } from "./src/client/client.ts";
import { NativeGuest } from "./src/client/guest.ts";
import type { TranscriptMedia } from "./src/client/media.ts";
import { languagePreference } from "./src/language.ts";
import { NativeApp } from "./src/NativeApp.tsx";

const PNG_BASE64 =
  "iVBORw0KGgoAAAANSUhEUgAAACAAAAAgCAIAAAD8GO2jAAAAhklEQVR4nO3R2w2AIBBE0S3NcqzDMq3CDpTEH4P7msXVSEjmU+4JSNs8pY4G8BtgX5cUoHTvewxg66ghAkodMnoFzLrf6PWJ3gB0w1k3AMnw123gKkFdGAiPAreOAElMaVLjP1TS5xigkak6IhBg2IIBOBnlrAtQGPMUAFSM83sYQDeA74EDDwmMiM7+ONUAAAAASUVORK5CYII=";
const PNG_BYTES = Uint8Array.from(atob(PNG_BASE64), (c) => c.charCodeAt(0));
const blob = "image/sample/user/1";
const guestBlob = "share/01020304/image/shared/user/1";
const picture = (blob: string) =>
  create(ItemSchema, {
    id: "user",
    kind: {
      case: "user",
      value: {
        text: "A private photo",
        images: [
          { blob, mediaType: "image/png", size: BigInt(PNG_BYTES.length), width: 32, height: 32 },
        ],
      },
    },
  });

const item = picture(blob);
const guestItem = picture(guestBlob);

mount(() => {
  languagePreference.set("en");
  const client = new NativeClient();
  const session = create(SessionSchema, {
    id: "sample",
    title: "Private conversation",
    agent: "fake",
    state: SessionState.IDLE,
  });
  Object.assign(client.snapshot, {
    phase: "paired",
    connected: true,
    sessionsReady: true,
    selected: session.id,
    networkId: "network",
    nodeId: "node",
    nodeName: "Studio",
    nodeOS: "macos",
    agents: [create(AgentSchema, { id: "fake", name: "Example" })],
    sessions: [session],
    items: [item],
    itemOffsets: new Map([[item.id, 0n]]),
    transcriptEpoch: new Uint8Array([1]),
    turnsReady: true,
    media: { [blob]: { status: "loaded", src: `data:image/png;base64,${PNG_BASE64}` } },
  });
  const listeners = new Set<(snapshot: Snapshot) => void>();
  client.watch = (fn) => {
    listeners.add(fn);
    fn({ ...client.snapshot });
    return () => {
      listeners.delete(fn);
    };
  };
  const update = (patch: Partial<Snapshot>) => {
    Object.assign(client.snapshot, patch);
    for (const fn of listeners) fn({ ...client.snapshot });
  };
  client.open = (selected) => update({ selected });
  client.findFiles = async () => ({ files: [] }) as never;
  let sharpBehavior: "ok" | "fail-once" = "ok";
  let sharpAttempts = 0;
  client.readSharpImage = async (id: string) => {
    sharpAttempts++;
    void Storage.setItem("sharp-attempts", String(sharpAttempts));
    if (sharpBehavior === "fail-once" && sharpAttempts === 1) {
      throw new Error("sharp failed");
    }
    if (id === blob) return `data:image/png;base64,${PNG_BASE64}`;
    return undefined;
  };

  const shared = create(SharedSchema, {
    id: new Uint8Array([1, 2, 3, 4]),
    share: new Uint8Array([5]),
    reach: { network: new Uint8Array(32).fill(1), nodeKey: new Uint8Array(32).fill(2) },
    grant: { title: "Shared build", sharer: "sam", level: ShareLevel.VIEW },
  });
  client.sharing.snapshot.shared = [shared];
  client.sharing.select = () => {};
  const original = State.open;
  let revoke: (() => void) | undefined;
  let guest: NativeGuest | undefined;
  let retained: TranscriptMedia | undefined;
  const remote = {
    watch(fn: (state: string) => void) {
      fn("connected");
      return () => {};
    },
    mirror: () => ({ synced: true, close() {} }),
    log(
      _name: string,
      handler: {
        reset: (offset: bigint, epoch: Uint8Array) => void;
        entries: (offset: bigint, data: Uint8Array[], synced: boolean) => void;
      },
    ) {
      handler.reset(0n, new Uint8Array([1]));
      handler.entries(0n, [toBinary(ItemSchema, guestItem)], true);
      return { close() {} };
    },
    readBlob: async () => ({
      size: PNG_BYTES.length,
      stream: new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(PNG_BYTES);
          controller.close();
        },
      }),
    }),
    close() {},
  };
  State.open = (async () =>
    ({
      guest: (_dial: unknown, options: { onError: (error: unknown) => void }) => {
        revoke = () => options.onError(new KeywireError("share-ended"));
        return remote;
      },
      close: async () => {},
    }) as never) as typeof State.open;
  client.guest = async () => {
    guest ??= new NativeGuest(shared, { keypair: { publicKey: new Uint8Array(32) } as never });
    return guest;
  };
  cleanup(() => {
    State.open = original;
    guest?.close();
  });
  return (
    <View class="flex-1 min-h-0">
      <View class="flex-row shrink-0">
        <Button
          testID="sharp-fail-once"
          onPress={() => {
            sharpBehavior = "fail-once";
            sharpAttempts = 0;
            void Storage.setItem("sharp-attempts", "0");
          }}
        >
          Sharp fail once
        </Button>
        <Button
          testID="local-preview"
          onPress={() => {
            const local = "local:preview:0";
            update({ items: [picture(local)], media: { [local]: client.snapshot.media[blob]! } });
          }}
        >
          Local preview
        </Button>
        <Button testID="offline" onPress={() => update({ connected: false })}>
          Disconnect
        </Button>
        <Button
          testID="deny"
          onPress={() =>
            update({ items: [], media: {}, sessionInvalidated: true, error: "Access lost" })
          }
        >
          Deny access
        </Button>
        <Button
          testID="delete"
          onPress={() =>
            update({
              sessions: [],
              sessionInvalidated: true,
              items: [],
              media: {},
              error: "This conversation is no longer available.",
            })
          }
        >
          Delete conversation
        </Button>
        <Button testID="revoke" onPress={() => revoke?.()}>
          Revoke
        </Button>
        <Button
          testID="before"
          onPress={() => {
            retained = guest?.media;
            void Storage.setItem("before", String(retained?.bytes));
          }}
        >
          Before
        </Button>
        <Button
          testID="after"
          onPress={() => {
            void Storage.setItem("after", String(retained?.bytes));
          }}
        >
          After
        </Button>
      </View>
      <View class="flex-1 min-h-0">
        <NativeApp client={client} />
      </View>
    </View>
  );
});
