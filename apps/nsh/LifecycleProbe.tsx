import "./src/runtime/message-channel.ts";
import { Button } from "agentui/native";
import { cleanup, mount, Storage, Text, View } from "nsh";
import { Window } from "nsh/desktop";
import { NativeClient } from "./src/client/client.ts";
import { resumeOnForeground } from "./src/client/lifecycle.ts";
import type { TerminalChannel } from "./src/client/node-store.ts";
import { install, machine } from "./src/client/resume-machines.ts";

function Probe() {
  const cluster = install([machine(1, { a: "First" })]);
  const client = new NativeClient();
  let ended = 0;
  let replies = 0;
  const report = () =>
    Storage.setItem("counts", JSON.stringify([cluster.connections.length, ended, replies]));
  client.watchNetwork((network) => {
    if (!network) return;
    Object.assign(network.transport, {
      syncRoster: async () => {
        replies++;
        await report();
      },
    });
    network.activeNode()!.terminalChannels.add({
      end() {
        ended++;
        void report();
      },
    } as TerminalChannel);
    cluster.connections.at(-1)!.link();
    cluster.connections.at(-1)!.tell();
    if (cluster.connections.length > 1) void report();
  });
  resumeOnForeground(client);
  void client.restore().then(report);
  cleanup(() => {
    void client.close();
    cluster.restore();
  });
  const jump = () => {
    const now = Date.now;
    Date.now = () => now() + 120_000;
    setTimeout(() => {
      Date.now = now;
    }, 8000);
  };
  const blur = () => {
    const main = Window.get("main")!;
    const other = Window.open(() => <Text>Other window</Text>, { id: "other", title: "Other" });
    other.focus();
    setTimeout(() => {
      main.focus();
      other.close();
      void report();
    }, 12_000);
  };
  const hide = () => {
    const main = Window.get("main")!;
    main.hide();
    setTimeout(() => {
      main.focus();
      void report();
    }, 2000);
  };
  return (
    <View>
      <Button testID="jump" onPress={jump}>
        Advance clock
      </Button>
      <Button testID="blur" onPress={blur}>
        Change focus
      </Button>
      <Button testID="hide" onPress={hide}>
        Hide
      </Button>
    </View>
  );
}

mount(() => (
  <Window id="main" title="Connection check">
    <Probe />
  </Window>
));
