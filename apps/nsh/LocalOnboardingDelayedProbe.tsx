import "./src/runtime/message-channel.ts";
import { cleanup, effect, mount, Storage, signal, View } from "nsh";
import { Button as BaseButton } from "nsh/base";
import { Window } from "nsh/desktop";
import { NativeClient } from "./src/client/client.ts";
import { type LocalNode, probeLocalNode } from "./src/client/local-node.ts";
import { managedNode } from "./src/managed-node.ts";
import { NativeApp } from "./src/NativeApp.tsx";

const SYNTHETIC_LOCAL: LocalNode = {
  network: "ab".repeat(32),
  key: "cd".repeat(32),
  name: "Studio Mac",
  networkName: "Acme Network",
  address: "127.0.0.1:7878",
  password: false,
};

mount(() => {
  const client = new NativeClient();
  // The macOS window host cannot replace native modules. Hold the same
  // scan reply here for window and headless runs.
  let advertise = () => {};
  const scan = new Promise<string>((resolve) => {
    const advert = {
      v: "1",
      net: "01".repeat(32),
      key: "02".repeat(32),
      name: "Other Node",
      resolved: "169.254.12.5",
      port: "7979",
    };
    advertise = () => resolve(JSON.stringify([advert]));
  });
  const starts = signal(0);
  const probes = signal(0);
  const stops = signal(0);
  const attempts = signal(0);
  const attached = signal(false);
  const connect = client.connectOwned.bind(client);
  client.connectOwned = async (key) => {
    attempts.set(attempts() + 1);
    return connect(key);
  };
  const probeFinished = signal(false);
  type Reply = ReturnType<typeof probeLocalNode>;
  let resolveProbe: ((node: LocalNode | undefined | Reply) => void) | undefined;
  let failBeforeKey = false;
  let persist = false;
  let saved = false;

  const network = managedNode(
    client,
    {
      exists: async () => saved,
      start: async () => {
        if (persist) saved = true;
        starts.set(starts() + 1);
        if (failBeforeKey) throw new Error("The helper timed out");
        return "invalid-synthetic-key";
      },
      stop: async () => {
        stops.set(stops() + 1);
      },
      status: async () => "running",
    },
    {
      pollMs: 60_000,
      probe: async () =>
        await new Promise<Awaited<Reply>>((resolve) => {
          probes.set(probes() + 1);
          resolveProbe = (found) => {
            probeFinished.set(true);
            resolve(found);
          };
        }),
    },
  );

  effect(() => {
    void Storage.setItem(
      "delayed-state",
      JSON.stringify({
        starts: starts(),
        busy: network.busy(),
        probes: probes(),
        stops: stops(),
        saved: network.exists(),
        owned: network.owned(),
        attempts: attempts(),
        attached: attached(),
        probeFinished: probeFinished(),
        localNode: network.localNode()?.name ?? null,
      }),
    );
  });

  cleanup(() => {
    resolveProbe?.(undefined);
    void client.close();
  });

  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="main"
      title="Vandra NSH"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <View class="flex-1 bg-background text-foreground">
        <NativeApp client={client} network={network} scanNearby={() => scan} />
        <View
          style={{
            position: "absolute",
            top: 56,
            right: 48,
            opacity: 0,
          }}
        >
          <BaseButton
            testID="probe-resolve-delayed"
            class="h-6 w-6"
            onPress={() => resolveProbe?.(SYNTHETIC_LOCAL)}
          >
            resolve
          </BaseButton>
          <BaseButton testID="probe-discover" class="h-6 w-6" onPress={advertise}>
            discover
          </BaseButton>
          <BaseButton
            testID="probe-empty"
            class="h-6 w-6"
            onPress={() => resolveProbe?.(undefined)}
          >
            empty
          </BaseButton>
          <BaseButton
            testID="probe-timeout"
            class="h-6 w-6"
            onPress={() =>
              resolveProbe?.(
                probeLocalNode({
                  timeoutMs: 60,
                  fetch: () => new Promise<Response>(() => {}),
                }),
              )
            }
          >
            timeout
          </BaseButton>
          <BaseButton
            testID="probe-interrupted"
            class="h-6 w-6"
            onPress={() =>
              resolveProbe?.(
                probeLocalNode({
                  fetch: async () =>
                    new Response(
                      new ReadableStream({
                        start(controller) {
                          controller.error(new Error("Broken response"));
                        },
                      }),
                    ),
                }),
              )
            }
          >
            interrupt
          </BaseButton>
          <BaseButton
            testID="probe-marker"
            class="h-6 w-6"
            onPress={() =>
              resolveProbe?.(
                probeLocalNode({ fetch: async () => new Response('{"vandra":"node"}') }),
              )
            }
          >
            marker
          </BaseButton>
          <BaseButton
            testID="probe-truncated"
            class="h-6 w-6"
            onPress={() =>
              resolveProbe?.(
                probeLocalNode({ fetch: async () => new Response('{"vandra":"node","node":') }),
              )
            }
          >
            truncated
          </BaseButton>
          <BaseButton
            testID="probe-start-timeout"
            class="h-6 w-6"
            onPress={() => {
              failBeforeKey = true;
              persist = true;
              void network.start("Sample Network");
            }}
          >
            fail
          </BaseButton>
          <BaseButton
            testID="probe-persist"
            class="h-6 w-6"
            onPress={() => {
              persist = true;
              void network.start("Sample Network");
            }}
          >
            save
          </BaseButton>
          <BaseButton
            testID="probe-start-helper"
            class="h-6 w-6"
            onPress={() => void network.start("Sample Network")}
          >
            start
          </BaseButton>
          <BaseButton
            testID="probe-attach"
            class="h-6 w-6"
            onPress={() => {
              void network
                .attach(client)
                .catch(() => {})
                .finally(() => attached.set(true));
            }}
          >
            attach
          </BaseButton>
        </View>
      </View>
    </Window>
  );
});
