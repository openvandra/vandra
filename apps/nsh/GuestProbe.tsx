import "./src/runtime/message-channel.ts";
import "./src/fixture-network.ts";
import { Remote, Uncertain } from "@openvandra/keywire/state";
import { ShareLevel } from "@vandra/app";
import { cleanup, keymap, mount, Picker, Storage, signal } from "nsh";
import { Window } from "nsh/desktop";
import first from "./.nsh/node.json";
import second from "./.nsh/node2.json";
import { NativeClient } from "./src/client/client.ts";
import { NativeApp } from "./src/NativeApp.tsx";

mount(() => {
  const pickFiles = Picker.pickFiles;
  Picker.pickFiles = async () =>
    [
      new File(["Synthetic guest attachment"], "synthetic-guest.txt", { type: "text/plain" }),
      new File(
        [
          Uint8Array.from(
            atob(
              "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a7V8AAAAASUVORK5CYII=",
            ),
            (c) => c.charCodeAt(0),
          ),
        ],
        "synthetic-guest.png",
        { type: "image/png" },
      ),
    ].map((file) => ({
      file,
      name: file.name,
      type: file.type,
      size: file.size,
      status: "read" as const,
    }));
  cleanup(() => {
    Picker.pickFiles = pickFiles;
  });
  const client = new NativeClient();
  const owner = new NativeClient();
  const showingOwner = signal(false);
  cleanup(
    owner.sharing.watch((held) => {
      void Storage.setItem(
        "owner-sharing",
        JSON.stringify({
          reviews: held.reviews.map((r) => r.id),
          attachments: held.reviews.flatMap((r) => r.attachments.map((file) => file.name)),
          commands: Object.fromEntries(held.commands),
        }),
      );
    }),
  );
  keymap.bind(
    {
      "mod+shift+u": () => {
        const original = Remote.prototype.command;
        Remote.prototype.command = async function (...args) {
          Remote.prototype.command = original;
          let id: Uint8Array | undefined;
          const unwatch = this.watchPending((pending) => {
            id = pending.find((command) => command.name === args[0])?.id.slice() ?? id;
          });
          try {
            await original.apply(this, args);
            if (!id) throw new Error("Synthetic command ID was not captured");
            throw new Uncertain(id, "Synthetic lost outcome");
          } finally {
            unwatch();
          }
        };
      },
    },
    { when: "always", overFocused: true },
  );

  const wait = (ready: () => boolean) =>
    new Promise<void>((resolve, reject) => {
      const timeout = setTimeout(() => {
        unwatch();
        reject(new Error("Synthetic guest setup timed out"));
      }, 15000);
      const unwatch = owner.watch(() => {
        if (ready())
          queueMicrotask(() => {
            clearTimeout(timeout);
            unwatch();
            resolve();
          });
      });
    });
  cleanup(
    client.watch((state) => {
      void Storage.setItem(
        "client",
        JSON.stringify({
          phase: state.phase,
          connected: state.connected,
          agents: state.agents.map((agent) => agent.id),
        }),
      );
    }),
  );
  cleanup(
    client.sharing.watch((held) => {
      void Storage.setItem("incoming-shares", String(held.shared.length));
    }),
  );
  const open = client.guest.bind(client);
  client.guest = async (shared) => {
    const guest = await open(shared);
    guest.watch(() => {
      void Storage.setItem(
        "guest",
        JSON.stringify({
          state: guest.connection.snapshot().state,
          commands: Object.fromEntries(guest.state),
          running: guest.view?.running,
          title: guest.view?.session?.title ?? guest.view?.title,
          archived: guest.view?.session?.unlisted,
          model: guest.view?.session?.model,
          compactions: guest.items.filter((item) => item.kind.case === "compaction").length,
          permission: guest.view?.session?.permission,
          queue: guest.view?.queued.map((entry) => ({ id: String(entry.id), text: entry.text })),
          items: guest.items.map((item) =>
            item.kind.case === "agent" || item.kind.case === "user" ? item.kind.value.text : "",
          ),
        }),
      );
    });
    return guest;
  };
  void (async () => {
    await owner.pair(second.invite);
    await wait(() => owner.snapshot.connected && owner.snapshot.agents.length > 0);
    await owner.create(second.project, "fake");
    await wait(() => owner.snapshot.sessions.length > 0);
    await owner.send("say Synthetic shared history");
    await wait(() =>
      owner.snapshot.items.some(
        (item) => item.kind.case === "agent" && item.kind.value.text === "Synthetic shared history",
      ),
    );
    const link = await owner.sharing.create(
      owner.snapshot.selected,
      "Synthetic shared conversation",
      owner.snapshot.items,
      {
        level: (first as typeof first & { guestManage?: boolean }).guestManage
          ? ShareLevel.MANAGE
          : ShareLevel.MESSAGE,
        expiresMs: BigInt(Date.now() + 3600000),
        scope: { kind: "whole" },
        review: true,
      },
    );
    await Storage.setItem("share-link", link);
    owner.open("");
    owner.sharing.select(true);
  })().catch((cause) => Storage.setItem("setup-error", String(cause)));
  keymap.bind(
    {
      "mod+shift+o": () => showingOwner.set(!showingOwner()),
      "mod+shift+r": () => {
        const share = owner.sharing.snapshot.shares[0];
        if (share) void owner.sharing.revoke(share.id);
      },
    },
    { when: "always", overFocused: true },
  );
  cleanup(() => {
    void client.close();
    void owner.close();
  });
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="guest-fixture"
      title="Vandra NSH"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <If when={showingOwner()} else={<NativeApp client={client} initialInvite={first.invite} />}>
        <NativeApp client={owner} />
      </If>
    </Window>
  );
});
