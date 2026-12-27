import "./src/runtime/message-channel.ts";
import "./src/fixture-network.ts";
import { ShareLevel } from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, Storage, signal } from "nsh";
import { Window } from "nsh/desktop";
import fixture from "./.nsh/node.json";
import { AnonymousWorkspace } from "./src/AnonymousWorkspace.tsx";
import { AnonymousShares } from "./src/client/anonymous.ts";
import { NativeClient } from "./src/client/client.ts";
import { NativeGuest } from "./src/client/guest.ts";

mount(() => {
  let record: string | null = null;
  const backing = {
    load: async () => record,
    save: async (value: string) => {
      record = value;
      await Storage.setItem("anonymous-saved", String(JSON.parse(value).length));
    },
    delete: async () => {
      record = null;
      await Storage.setItem("anonymous-saved", "0");
    },
  };
  const owner = new NativeClient();
  const show = signal(true);
  const original = NativeGuest.prototype.watch;
  NativeGuest.prototype.watch = function (listener: () => void) {
    return original.call(this, () => {
      listener();
      void Storage.setItem(
        "anonymous-state",
        JSON.stringify({
          connected: this.connected,
          anonymous: !this.identity.network,
          items: this.items.map((item) => (item.kind.case === "agent" ? item.kind.value.text : "")),
          ended: this.connection.snapshot().state === "ended",
        }),
      );
    });
  };
  cleanup(() => {
    NativeGuest.prototype.watch = original;
    void owner.close();
  });
  const wait = async (check: () => boolean) => {
    for (let i = 0; i < 200; i++) {
      if (check()) return;
      await new Promise((r) => setTimeout(r, 50));
    }
    throw new Error("Synthetic owner timed out.");
  };
  void (async () => {
    await owner.pair(fixture.invite);
    await wait(() => owner.snapshot.connected && owner.snapshot.agents.length > 0);
    await owner.create(fixture.project, "fake");
    await wait(() => !!owner.snapshot.selected);
    await owner.send("say Anonymous shared history");
    await wait(() =>
      owner.snapshot.items.some(
        (item) => item.kind.case === "agent" && item.kind.value.text === "Anonymous shared history",
      ),
    );
    const link = await owner.sharing.create(
      owner.snapshot.selected,
      "Synthetic anonymous share",
      owner.snapshot.items,
      {
        level: ShareLevel.MESSAGE,
        expiresMs: BigInt(Date.now() + 3600000),
        scope: { kind: "whole" },
        review: false,
      },
    );
    await Storage.setItem("anonymous-link", link);
  })().catch((cause) => Storage.setItem("anonymous-setup-error", String(cause)));
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="anonymous-probe"
      title="Synthetic anonymous sharing"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <Button testID="anonymous-reopen" onPress={() => show.set(!show())}>
        Reopen anonymous workspace
      </Button>
      <If when={show()}>
        <AnonymousWorkspace
          store={Promise.resolve(new AnonymousShares(backing))}
          onBack={() => show.set(false)}
        />
      </If>
    </Window>
  );
});
