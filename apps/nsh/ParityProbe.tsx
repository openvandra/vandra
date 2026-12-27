import "./src/runtime/message-channel.ts";
import { ShareLevel } from "@vandra/app";
import { cleanup, keymap, mount, Picker, Storage, signal } from "nsh";
import { Window } from "nsh/desktop";
import fixture from "./.nsh/node.json";
import { AnonymousShares, OpenAnonymousInvite } from "./src/client/anonymous.ts";
import { NativeClient } from "./src/client/client.ts";
import { NativeGuest } from "./src/client/guest.ts";
import { filePanel } from "./src/disk-file.ts";
import { Guest } from "./src/Guest.tsx";
import { NativeApp } from "./src/NativeApp.tsx";

mount(() => {
  const pickFiles = Picker.pickFiles;
  Picker.pickFiles = async () => {
    const file = new File(["Synthetic attachment bytes."], "synthetic.txt", { type: "text/plain" });
    return [{ file, name: file.name, type: file.type, size: file.size, status: "read" as const }];
  };
  const pickPanel = filePanel.pick;
  filePanel.pick = async () => (await Picker.pickFiles()).flatMap(({ file }) => file ?? []);
  cleanup(() => {
    Picker.pickFiles = pickFiles;
    filePanel.pick = pickPanel;
  });
  const client = new NativeClient();
  cleanup(() => void client.close());
  cleanup(
    client.watch(
      (state) =>
        void Storage.setItem(
          "client",
          JSON.stringify({
            phase: state.phase,
            networkName: state.networkName,
            connected: state.connected,
            selected: state.selected,
            projects: state.projects.map((project) => ({ path: project.path })),
            sessions: state.sessions.map((s) => ({
              id: s.id,
              title: s.title,
              state: s.state,
              cwd: s.cwd,
            })),
            providers: state.providers.map((provider) => ({
              id: provider.id,
              name: provider.name,
            })),
            agents: state.agents.map((a) => ({ id: a.id })),
            loadedImages: Object.values(state.media).filter((image) => image.status === "loaded")
              .length,
            items: state.items.map((i) => ({
              id: i.id,
              kind: i.kind.case,
              text: i.kind.case === "agent" || i.kind.case === "user" ? i.kind.value.text : "",
            })),
            turnPrompts: state.turnRecords.map((turn) => ({ id: turn.id, prompt: turn.prompt })),
            requests: state.requests.map((r) => ({
              id: r.id,
              sessionId: r.sessionId,
              kind: r.kind.case,
            })),
          }),
        ),
    ),
  );
  cleanup(
    client.exits.watch(
      (value) =>
        void Storage.setItem(
          "exits",
          JSON.stringify({
            off: value.participation?.off,
            fixed: value.participation?.fixed,
            pending: value.pending,
            error: value.error,
            grants: value.grants.length,
          }),
        ),
    ),
  );
  const wait = (ready: () => boolean) =>
    new Promise<void>((resolve, reject) => {
      if (ready()) {
        resolve();
        return;
      }
      const timer = setTimeout(() => {
        unwatch();
        reject(new Error("Synthetic parity state timed out"));
      }, 15000);
      const unwatch = client.watch(() => {
        if (ready()) {
          clearTimeout(timer);
          unwatch();
          resolve();
        }
      });
    });
  const guest = signal<NativeGuest | undefined>(undefined);
  const showingGuest = signal(false);
  let guestLink = "";
  let reviewGuest: NativeGuest | undefined;
  cleanup(() => reviewGuest?.close());
  let unwatchGuest: (() => void) | undefined;
  cleanup(() => {
    unwatchGuest?.();
    guest()?.close();
  });
  const openGuest = async () => {
    try {
      if (!guest()) {
        let saved: string | null = null;
        const store = new AnonymousShares({
          load: async () => saved,
          save: async (value) => {
            saved = value;
          },
          delete: async () => {
            saved = null;
          },
        });
        const invite = new OpenAnonymousInvite(guestLink);
        const id = await invite.open("Synthetic reader", store, new AbortController().signal);
        const record = await store.get(id);
        if (!record) throw new Error("Synthetic guest identity was not saved");
        const connection = new NativeGuest(record.shared, record.identity);
        unwatchGuest = connection.watch(
          () =>
            void Storage.setItem(
              "guest-ready",
              String(connection.connected && connection.items.length > 0),
            ),
        );
        guest.set(connection);
      }
      showingGuest.set(true);
    } catch (cause) {
      await Storage.setItem("guest-error", String(cause));
    }
  };
  keymap.bind({ "mod+shift+2": () => void openGuest() }, { when: "always", overFocused: true });
  cleanup(
    client.browser.watch(
      (state) =>
        void Storage.setItem(
          "browser-state",
          JSON.stringify({
            error: state.error,
            panes: state.panes?.length ?? 0,
            tabs: state.tabs.map((tab) => ({
              id: tab.id,
              pane: tab.pane,
              frame: !!tab.remote?.frame?.src,
            })),
            errors: state.tabs.flatMap((tab) => (tab.error ? [tab.error] : [])),
            frames: state.tabs.filter((tab) => !!tab.remote?.frame?.src).length,
          }),
        ),
    ),
  );
  const openBrowser = async () => {
    try {
      if (!client.browser.snapshot.tabs.some((tab) => tab.pages.some((page) => page.url))) {
        client.browser.newTab();
        await client.browser.navigate(client.browser.snapshot.active!, fixture.browser, "address");
      }
      client.browser.layout({
        tabs: client.browser.snapshot.tabs.map((tab) => ({
          ...tab,
          pages: [...tab.pages],
          pane: undefined,
        })),
        active: client.browser.snapshot.tabs[0]?.id ?? null,
      });
    } catch (cause) {
      await Storage.setItem("browser-error", String(cause));
    }
  };
  keymap.bind({ "mod+shift+4": () => void openBrowser() }, { when: "always", overFocused: true });
  keymap.bind(
    {
      "mod+shift+5": () =>
        void (async () => {
          try {
            if (
              client.browser.snapshot.tabs.filter((tab) => tab.pages.some((page) => page.url))
                .length < 2
            ) {
              client.browser.newTab();
              await client.browser.navigate(
                client.browser.snapshot.active!,
                `${fixture.browser}/second`,
                "address",
              );
            }
            await new Promise((resolve) => setTimeout(resolve, 500));
            const tabs = client.browser.snapshot.tabs
              .filter((tab) => tab.pages.some((page) => page.url))
              .slice(0, 2);
            client.browser.layout({
              tabs: tabs.map((tab, index) => ({
                ...tab,
                pages: [...tab.pages],
                pane: `pane-${index}`,
              })),
              active: tabs[0]!.id,
              panes: tabs.map((tab, index) => ({ id: `pane-${index}`, active: tab.id })),
            });
          } catch (cause) {
            await Storage.setItem("browser-error", String(cause));
          }
        })(),
    },
    { when: "always", overFocused: true },
  );
  let seeded = false;
  const seed = async () => {
    if (seeded) return;
    seeded = true;
    try {
      for (const [title, prompt] of [
        [
          "Markdown and tools",
          "say ## Synthetic release notes\n\nA **deterministic** reply with `inline code`.\n\n- First task\n- Second task\n\n```ts\nconst ready = true;\n```",
        ],
        ["Images", "shot"],
        ["Diff", "diff"],
        ["Plan", "plan Read,Edit,Verify"],
        ["Permission request", "ask synthetic approval"],
        ["Questions", "questions"],
        ["Running and queue", "wait"],
      ]) {
        await client.create(fixture.project, "fake");
        const id = client.snapshot.selected;
        await client.renameSession(id, title!);
        await client.send(prompt!);
        if (title !== "Running and queue")
          await wait(() => client.snapshot.items.some((i) => i.kind.case === "user"));
        if (title === "Markdown and tools") {
          await wait(() => client.snapshot.sessions.find((s) => s.id === id)?.state === 1);
          await client.send("steps read synthetic.ts; edit synthetic.ts; test synthetic.ts");
          await wait(() => client.snapshot.sessions.find((s) => s.id === id)?.state === 1);
        } else if (title === "Images" || title === "Plan" || title === "Diff") {
          await wait(() => client.snapshot.items.some((i) => i.kind.case === "agent"));
        } else if (title === "Running and queue") {
          await wait(() => client.snapshot.sessions.find((s) => s.id === id)?.state === 2);
          await client.send("say A queued synthetic reply.");
        } else await wait(() => client.snapshot.requests.some((r) => r.sessionId === id));
      }
      const shared = client.snapshot.sessions.find((row) => row.title === "Markdown and tools")!;
      client.open(shared.id);
      await wait(
        () =>
          client.snapshot.selected === shared.id &&
          client.snapshot.items.some((item) => item.kind.case === "agent"),
      );
      const links: string[] = [];
      for (let i = 0; i < 3; i++)
        links.push(
          await client.sharing.create(
            shared.id,
            "Synthetic shared conversation with a deliberately long title that must remain inside its column",
            client.snapshot.items,
            {
              level: ShareLevel.MESSAGE,
              expiresMs: BigInt(Date.now() + 3600000),
              scope: { kind: "whole" },
              review: false,
            },
          ),
        );
      await client.create(fixture.project, "fake");
      const reviewSession = client.snapshot.selected;
      await client.renameSession(reviewSession, "Guest review");
      const reviewLink = await client.sharing.create(
        reviewSession,
        "Synthetic review conversation",
        [],
        {
          level: ShareLevel.MESSAGE,
          expiresMs: BigInt(Date.now() + 3600000),
          scope: { kind: "whole" },
          review: true,
        },
      );
      let savedReview: string | null = null;
      const reviewStore = new AnonymousShares({
        load: async () => savedReview,
        save: async (value) => {
          savedReview = value;
        },
        delete: async () => {
          savedReview = null;
        },
      });
      const reviewInvite = new OpenAnonymousInvite(reviewLink);
      const reviewId = await reviewInvite.open(
        "Synthetic reviewer",
        reviewStore,
        new AbortController().signal,
      );
      const reviewRecord = await reviewStore.get(reviewId);
      if (!reviewRecord) throw new Error("Synthetic review identity was not saved");
      reviewGuest = new NativeGuest(reviewRecord.shared, reviewRecord.identity);
      await new Promise<void>((resolve, reject) => {
        const timeout = setTimeout(() => {
          stop();
          reject(new Error("Synthetic review connection timed out"));
        }, 15000);
        const stop = reviewGuest!.watch(() => {
          if (reviewGuest!.connected && reviewGuest!.view)
            queueMicrotask(() => {
              clearTimeout(timeout);
              stop();
              resolve();
            });
        });
      });
      await reviewGuest.send("say A synthetic message awaiting review.", false);
      guestLink = links[0]!;
      await Storage.setItem("web-share-links", JSON.stringify(links.slice(1)));
      await Storage.setItem("seeded", "true");
    } catch (cause) {
      await Storage.setItem("seed-error", String(cause));
    }
  };
  keymap.bind({ "mod+shift+1": () => void seed() }, { when: "always", overFocused: true });
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="parity"
      title="Vandra NSH"
      defaultSize={{ width: 1440, height: 900 }}
    >
      <If when={!showingGuest()}>
        <NativeApp client={client} />
      </If>
      <If when={showingGuest() && guest()}>
        <Guest guest={guest()!} onBack={() => showingGuest.set(false)} />
      </If>
    </Window>
  );
});
