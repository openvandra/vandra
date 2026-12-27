import { AgentAppPage } from "agentui/native";
import { cleanup, mount, Storage } from "nsh";
import { Window } from "nsh/desktop";
import { BridgeAccounts } from "./src/BridgeAccounts.tsx";
import { bridgeFixture } from "./src/fixture-bridges.ts";

mount(() => {
  const fixture = bridgeFixture();
  cleanup(
    fixture.client.watch(
      (state) =>
        void Storage.setItem("bridge", JSON.stringify({ ...state, kept: fixture.kept.size })),
    ),
  );
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="bridge-fixture"
      title="Synthetic bridge accounts"
      defaultSize={{ width: 960, height: 760 }}
    >
      <AgentAppPage title="Own configuration">
        <BridgeAccounts client={fixture.client} connected />
      </AgentAppPage>
    </Window>
  );
});
