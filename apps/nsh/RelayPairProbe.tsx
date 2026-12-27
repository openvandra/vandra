import "./src/runtime/message-channel.ts";
import { DOMAIN } from "@vandra/app";
import { cleanup, mount, Storage } from "nsh";
import { Window } from "nsh/desktop";
import fixture from "./.nsh/node.json";
import { NativeClient } from "./src/client/client.ts";
import { pairingTarget } from "./src/client/invite.ts";
import { pairIdentity } from "./src/client/pair.ts";
import { restrictFixtureSocketsTo } from "./src/fixture-network.ts";
import { NativeApp } from "./src/NativeApp.tsx";

mount(() => {
  const owner = new NativeClient();
  const joining = new NativeClient();
  cleanup(
    joining.watch(
      (state) =>
        void Storage.setItem(
          "joining",
          JSON.stringify({
            phase: state.phase,
            connected: state.connected,
            error: state.error,
            agents: state.agents.length,
          }),
        ),
    ),
  );
  cleanup(
    owner.networkSettings.watch((state) => {
      if (state.invite?.reach) void Storage.setItem("reach-code", state.invite.reach);
    }),
  );
  restrictFixtureSocketsTo(fixture.relay);
  const target = pairingTarget(fixture.invite);
  delete target.secret;
  target.data = new TextEncoder().encode(
    JSON.stringify({ os: "macos", password: "synthetic-password" }),
  );
  void pairIdentity(target, {
    app: "vandra",
    domain: DOMAIN,
    name: "Synthetic owner",
    store: owner.store,
  })
    .then(() => owner.restore())
    .then(() => owner.networkSettings.select("pair"))
    .catch((cause) => Storage.setItem("owner-error", String(cause)));
  cleanup(() => {
    void owner.close();
    void joining.close();
  });
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="main"
      title="Synthetic relay pairing"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <NativeApp client={joining} />
    </Window>
  );
});
