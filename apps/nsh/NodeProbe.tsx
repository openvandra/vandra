import "./src/runtime/message-channel.ts";
import { Remote, Uncertain } from "@openvandra/keywire/state";
// biome-ignore lint/style/useNodejsImportProtocol: NSH native filesystem module.
import { readdir } from "fs/promises";
import { cleanup, keymap, mount, Storage } from "nsh";
import { Window } from "nsh/desktop";
import fixtureData from "./.nsh/node.json";
import { answerKeys, bindKeys } from "./key-probe.ts";
import { reportKeyboard } from "./keyboard-probe.ts";
import { NativeClient } from "./src/client/client.ts";
import { isPhone } from "./src/client/device-os.ts";
import { identityDeviceStore } from "./src/client/identity-store.ts";
import { keychainDeviceStore } from "./src/client/keychain-store.ts";
import { resumeOnForeground } from "./src/client/lifecycle.ts";
import { navigation } from "./src/client/navigation.ts";
import { measuredAsync, profileValues, resetProfile } from "./src/client/profile.ts";
import {
  holdFixtureOffline,
  interruptFixtureConnections,
  restrictFixtureSocketsTo,
} from "./src/fixture-network.ts";
import { fileIdentityStore } from "./src/identity.ts";
import { NativeApp } from "./src/NativeApp.tsx";
import { shareFile } from "./src/share-file.ts";
import { shownFiles } from "./src/views/shownFiles.ts";

const fixture: {
  invite: string;
  project: string;
  account?: string;
  relay?: string;
  voice?: string;
} = fixtureData;

if (fixture.relay) restrictFixtureSocketsTo(fixture.relay);

mount(() => {
  reportKeyboard();
  // A walk may be in a text field, which otherwise takes the key.
  keymap.bind(
    {
      "mod+shift+9": interruptFixtureConnections,
      "mod+shift+o": () => holdFixtureOffline(true),
      "mod+shift+k": () => holdFixtureOffline(false),
    },
    { when: "always", overFocused: true },
  );
  let audioFrames = 0;
  const capture = fixture.voice
    ? {
        start: async () => {
          audioFrames = 1;
          return 1;
        },
        next: async () => (audioFrames-- > 0 ? btoa("\0".repeat(3200)) : null),
        finish: async () => {},
        stop: async () => {
          await Storage.setItem("microphone-stopped", "true");
        },
      }
    : undefined;
  const client = new NativeClient(
    fixture.account
      ? isPhone()
        ? identityDeviceStore(fileIdentityStore(fixture.account))
        : keychainDeviceStore(fixture.account)
      : undefined,
  );
  cleanup(answerKeys(client));
  const joining: NativeClient[] = [];
  cleanup(() => {
    for (const peer of joining) void peer.close();
  });
  keymap.bind(
    {
      "mod+shift+j": () => {
        if (joining.length >= 2) return;
        const peer = new NativeClient();
        joining.push(peer);
        peer.watch((snapshot) => {
          void Storage.setItem(
            "joining",
            JSON.stringify({
              connected: snapshot.connected,
              phase: snapshot.phase,
              error: snapshot.error,
            }),
          );
        });
        void peer
          .pair(client.networkSettings.snapshot.invite?.links[0] ?? fixture.invite)
          .catch((cause) => Storage.setItem("joining-error", String(cause)));
      },
    },
    { when: "always" },
  );

  cleanup(
    client.networkSettings.watch((value) => {
      void Storage.setItem(
        "network-settings",
        JSON.stringify({ ...value, commands: [...value.commands] }, (_, entry) =>
          typeof entry === "bigint" ? String(entry) : entry,
        ),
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
    { when: "always" },
  );
  const shownFixture = () =>
    client.snapshot.items
      .flatMap((item) =>
        item.kind.case === "toolResult"
          ? shownFiles("show_files", item.kind.value.output).files
          : [],
      )
      .find((file) => file.name === "synthetic.txt");
  bindKeys(
    {
      "mod+shift+f": () => {
        const item = client.snapshot.items.findLast((i) => i.kind.case === "agent");
        if (item)
          void client
            .fork(item.id)
            .then((id) => Storage.setItem("forked", id))
            .catch((error) => Storage.setItem("fork-error", String(error)));
      },
      "mod+shift+b": () => {
        void (async () => {
          await client.renameDevice(client.snapshot.ownKey, "Synthetic renamed phone");
          try {
            await client.keepDevice(client.snapshot.ownKey);
          } catch (error) {
            await Storage.setItem("keep-error", String(error));
          }
          await client.addProject(fixture.project);
          await client.saveDefaults({ agent: "fake" });
          await client.saveDefaults({ agent: "fake" }, fixture.project);
          await client.setPriceSource("catalog");
          try {
            await client.renameDevice(client.snapshot.ownKey, "\u0000");
          } catch {
            await Storage.setItem("invalid-device-name", "rejected");
          }
          await Storage.setItem("management-done", "true");
        })().catch((error) => Storage.setItem("management-error", String(error)));
      },
      "mod+shift+x": () => {
        void client
          .revokeDevice(client.snapshot.ownKey)
          .then(() => Storage.setItem("revoke-done", "true"))
          .catch((error) => Storage.setItem("revoke-error", String(error)));
      },
      "mod+shift+m": () => {
        void client
          .setModel({ provider: "", model: "synthetic-model", effort: "" })
          .catch((error) => Storage.setItem("settings-error", String(error)));
      },
      "mod+shift+p": () => {
        void client
          .setPermission("full")
          .catch((error) => Storage.setItem("settings-error", String(error)));
      },
      "mod+shift+i": () => {
        void client
          .setPermission("not-offered")
          .catch((error) => Storage.setItem("invalid-permission", String(error)));
      },
      "mod+shift+d": () => {
        void client.send(
          `call show_files ${JSON.stringify({ paths: [`${fixture.project}/synthetic.txt`] })}`,
        );
      },
      "mod+shift+5": () => {
        const file = new File(["Synthetic attachment bytes."], "synthetic.txt", {
          type: "text/plain",
        });
        void client
          .send("say Native attachment received.", [file])
          .catch((error) => Storage.setItem("upload-error", String(error)));
      },
      "mod+shift+3": () => {
        const file = shownFixture();
        if (file)
          void client
            .downloadFile(file.blob)
            .then((value) => Storage.setItem("download", new TextDecoder().decode(value.data)))
            .catch((error) => Storage.setItem("download-error", String(error)));
      },
      "mod+shift+4": () => {
        void Storage.setItem("share-started", "true");
        const file = shownFixture();
        if (file)
          void client
            .downloadFile(file.blob)
            .then(shareFile)
            .then(async () => {
              // biome-ignore lint/suspicious/noTemplateCurlyInString: NSH resolves its private data root.
              const remaining = await readdir("${dataDir}/shared-files");
              await Storage.setItem("share-remaining", JSON.stringify(remaining));
              await Storage.setItem("shared", "done");
            })
            .catch((error) => Storage.setItem("share-error", String(error)));
      },
    },
    { when: "always" },
  );

  keymap.bind(
    {
      "mod+shift+1": resetProfile,
      "mod+shift+2": () => {
        void Storage.setItem("profile", JSON.stringify(profileValues()));
      },
    },
    { when: "always", overFocused: true },
  );
  bindKeys(
    {
      "mod+shift+0": () => {
        void client.forget();
      },
    },
    { when: "always" },
  );
  bindKeys(
    {
      "mod+shift+6": () => {
        void client.resume();
      },
    },
    { when: "always" },
  );
  keymap.bind(
    {
      "mod+shift+8": () => {
        void client.create(fixture.project);
      },
    },
    { when: "always", overFocused: true },
  );
  keymap.bind(
    { "mod+shift+7": () => client.open(client.snapshot.selected) },
    { when: "always", overFocused: true },
  );
  cleanup(
    client.watch((state) => {
      void measuredAsync("fixtureStorage", () =>
        Storage.setItem(
          "client",
          JSON.stringify({
            ...state,
            turnRecords: undefined,
            transcriptBase: state.transcriptBase?.toString(),
            queueEntries: state.queueEntries?.map((entry) => ({
              id: String(entry.id),
              text: entry.text,
            })),
            hours: undefined,
            prices: undefined,
            childDefaults: state.childDefaults ? { agent: state.childDefaults.agent } : undefined,
            projectDefaults: Array.from(state.projectDefaults, ([path, value]) => ({
              path,
              agent: value.agent,
            })),
            usageReady: state.hours !== undefined,
            priceSource: state.prices?.source,
            usage: state.usage.map((u) => ({ agent: u.agent, native: u.native })),
            ownCommands: Object.fromEntries(state.ownCommands),
            providerCommands: Object.fromEntries(state.providerCommands),
            voice: state.voice ? { kind: state.voice.kind } : undefined,
            providers: state.providers.map((p) => ({
              id: p.id,
              name: p.name,
              noKey: p.noKey,
              models: p.models,
            })),
            attachments: Object.fromEntries(
              Object.entries(state.attachments).map(([id, files]) => [
                id,
                files.map((file) => ({ name: file.name, blob: file.blob })),
              ]),
            ),
            media: Object.fromEntries(
              Object.entries(state.media).map(([id, image]) => [
                id,
                { status: image.status, error: image.error },
              ]),
            ),
            queued: state.queued,
            order: [
              ...navigation(state.sessions, state.projects).projects.flatMap(
                (p) => p.conversations,
              ),
              ...navigation(state.sessions, state.projects).loose,
            ].map((s) => s.id),
            sessions: state.sessions.map((s) => ({
              id: s.id,
              title: s.title,
              retry: s.retry ? { attempt: s.retry.attempt } : undefined,
              elsewhere: !!s.elsewhere,
              cwd: s.cwd,
              native: s.native,
              state: s.state,
              model: s.model,
              permission: s.permission,
            })),
            requests: state.requests.map((r) => ({
              id: r.id,
              sessionId: r.sessionId,
              kind: r.kind.case,
              answered: !!r.answer,
            })),
            devices: state.devices.map((d) => ({ key: d.key, name: d.name })),
            projects: state.projects.map((p) => ({ path: p.path, hidden: p.hidden })),
            agents: state.agents.map((a) => ({ id: a.id, ownOff: a.ownOff })),
            items: state.items.map((i) => ({
              id: i.id,
              kind: i.kind.case,
              tool: i.kind.case === "toolCall" ? i.kind.value.title : "",
              text: i.kind.case === "agent" || i.kind.case === "user" ? i.kind.value.text : "",
            })),
          }),
        ),
      );
    }),
  );
  cleanup(
    client.sharing.watch((state) => {
      void Storage.setItem(
        "sharing",
        JSON.stringify({
          shares: state.shares.map((share) => ({ state: share.state, session: share.session })),
          error: state.error,
        }),
      );
    }),
  );
  cleanup(
    client.projectSettings.watch((state) => {
      void Storage.setItem(
        "project-settings",
        JSON.stringify({ ...state, commands: Object.fromEntries(state.commands) }, (_, value) =>
          typeof value === "bigint" ? String(value) : value,
        ),
      );
    }),
  );
  cleanup(
    client.creation.watch((state) => {
      void Storage.setItem("creation", JSON.stringify(state));
    }),
  );
  if (fixture.account) void client.restore();
  cleanup(() => {
    void client.close();
  });
  const Content = () => {
    resumeOnForeground(client);
    return (
      <NativeApp
        capture={capture}
        client={client}
        initialInvite={fixture.invite}
        persistent={!!fixture.account}
      />
    );
  };
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="main"
      title="Vandra NSH"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <Content />
    </Window>
  );
});
