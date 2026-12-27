import { create, toBinary } from "@bufbuild/protobuf";
import { PAIRINGS, PairingSchema, REVIEWS, ReviewSchema } from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { createBlackholeRemote } from "./src/client/blackhole-remote.ts";
import type { NativeClient, Snapshot } from "./src/client/client.ts";
import { NetworkSettingsClient } from "./src/client/network-settings.ts";
import { SharingClient } from "./src/client/sharing.ts";
import { NetworkSettings } from "./src/NetworkSettings.tsx";
import { Sharing } from "./src/Sharing.tsx";

mount(() => {
  const pairing = signal(false);
  const sharing = new SharingClient();
  const networkSettings = new NetworkSettingsClient();
  const bh = createBlackholeRemote({
    collections: {
      [REVIEWS]: [
        {
          id: "r",
          data: toBinary(
            ReviewSchema,
            create(ReviewSchema, {
              id: "r",
              session: "s",
              text: "Review this",
            }),
          ),
        },
      ],
      [PAIRINGS]: [
        {
          id: "p",
          data: toBinary(
            PairingSchema,
            create(PairingSchema, {
              id: "p",
              code: "123456",
              expiresMs: BigInt(Date.now() + 120000),
            }),
          ),
        },
      ],
    },
  });
  const state = {
    nodeId: "node",
    connected: true,
    devices: [],
    sessions: [],
  } as unknown as Snapshot;
  const client = { sharing, networkSettings } as NativeClient;
  sharing.attach(bh.remote, "node");
  networkSettings.attach(bh.remote, "node");
  cleanup(
    sharing.watch((held) => {
      void Storage.setItem("review", held.commands.get("r")?.phase ?? "idle");
    }),
  );
  cleanup(() => {
    sharing.attach();
    networkSettings.attach(undefined);
  });
  return (
    <Window id="decisions" title="Decisions">
      <View class="flex-1">
        <Button testID="pair" onPress={() => pairing.set(true)}>
          Show pairing
        </Button>
        <Button
          testID="refuse"
          onPress={() => {
            bh.setOutcome("default", {
              state: "rejected",
              message: "Review refused",
              code: "denied",
              epoch: new Uint8Array([1]),
              digest: new Uint8Array([2]),
            });
          }}
        >
          Record refusal
        </Button>
        <If
          when={pairing()}
          else={
            <Sharing
              client={client}
              state={state}
              view="reviews"
              onViewChange={() => {}}
              onSession={() => {}}
            />
          }
        >
          <NetworkSettings client={client} state={state} page="pair" />
        </If>
      </View>
    </Window>
  );
});
