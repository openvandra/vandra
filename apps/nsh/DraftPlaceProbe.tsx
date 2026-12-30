import "./src/runtime/message-channel.ts";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Failure, type Remote, Uncertain } from "@openvandra/keywire/state";
import {
  AddWorktreeSchema,
  AgentSchema,
  ChangesSchema,
  CheckoutSchema,
  CreateSessionSchema,
  DirectoriesSchema,
  ListWorktreesSchema,
  PastSessionSchema,
  ProjectSchema,
  ProviderSchema,
  SessionSchema,
  WorktreesSchema,
} from "@vandra/app";
import { cleanup, keymap, mount, Storage } from "nsh";
import { NativeClient, type Snapshot } from "./src/client/client.ts";
import type { CreationSnapshot } from "./src/client/creation.ts";
import { filePanel } from "./src/disk-file.ts";
import { storedDrafts } from "./src/draft-box.ts";
import { answering } from "./src/fixture-remote.ts";
import { NativeApp } from "./src/NativeApp.tsx";
import { pressNotice } from "./src/notifications.ts";

// Two machines with projects of their own, a repository's checkouts, and
// drafts kept on the device. What a test stores beforehand goes wrong once.
const count = async (what: string) => {
  const next = Number((await Storage.getItem(what)) ?? 0) + 1;
  await Storage.setItem(what, String(next));
  return next;
};
const once = async (what: string) => {
  if ((await Storage.getItem(what)) !== "yes") return false;
  await Storage.setItem(what, "done");
  return true;
};
const later = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));
const agent = create(AgentSchema, {
  id: "fake",
  name: "Synthetic agent",
  models: [{ id: "", name: "Synthetic model", efforts: [{ id: "high", name: "High" }] }],
  permissions: [
    { id: "ask", label: "Ask first" },
    { id: "full", label: "Full access" },
  ],
});
mount(() => {
  const client = new NativeClient(undefined, storedDrafts("synthetic"));
  const createSession = client.creation.create;
  const projects = {
    laptop: ["/laptop/app", "/laptop/site"],
    server: ["/server/api", "/server/one/tools", "/server/two/tools"],
  };
  const machine = (node: keyof typeof projects) => ({
    nodeId: node,
    nodeName: node,
    projects: projects[node].map((path) => create(ProjectSchema, { path })),
    sessions: ["first", "second"].map((id) =>
      create(SessionSchema, {
        id,
        title: `Synthetic ${id}`,
        agent: "fake",
        effort: "high",
        cwd: projects[node][0],
      }),
    ),
  });
  Object.assign(client.snapshot, {
    phase: "paired",
    connected: true,
    networkName: "Synthetic",
    sessionsReady: true,
    nodeOS: "macos",
    topology: [
      { id: "laptop", name: "laptop", os: "macos", connection: "connected" },
      { id: "server", name: "server", os: "linux", connection: "connected" },
      { id: "away", name: "away", os: "linux", connection: "disconnected" },
    ],
    agents: [agent],
    ...machine("laptop"),
  });
  // The view and the macOS notification handler subscribe independently.
  const listeners = new Set<(state: Snapshot) => void>();
  const update = (next: object) => {
    client.snapshot = { ...client.snapshot, ...next };
    for (const listener of listeners) listener(client.snapshot);
  };
  client.watch = (listener) => {
    listeners.add(listener);
    listener(client.snapshot);
    return () => {
      listeners.delete(listener);
    };
  };
  const history = async () => {
    await later(1500);
    // The project's last conversation ran in a worktree of its own.
    const last = create(SessionSchema, {
      id: "last",
      title: "Synthetic last",
      agent: "fake",
      cwd: "/worktrees/last",
      checkout: "/laptop/app",
      createdMs: 5n,
    });
    update({ sessionsReady: true, sessions: [...machine("laptop").sessions, last] });
  };
  void Storage.getItem("slow-history").then((slow) => {
    if (slow) update({ sessionsReady: false, sessions: [] });
  });
  const made: string[] = [];
  const branches = ["release"];
  let releaseListing: (() => void) | undefined;
  let releaseProject: (() => void) | undefined;
  let releaseFiles: (() => void) | undefined;
  const pick = filePanel.pick;
  filePanel.pick = async () => {
    await new Promise<void>((resolve) => {
      releaseFiles = resolve;
      void Storage.setItem("picking", "waiting");
    });
    const png = atob(
      "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAAAAAA6fptV" +
        "AAAACklEQVR4nGNoAAAAggCBd81ytgAAAABJRU5ErkJggg==",
    );
    const data = Uint8Array.from(png, (c) => c.charCodeAt(0));
    return [new File([data], "sample.png", { type: "image/png" })];
  };
  cleanup(() => {
    filePanel.pick = pick;
  });
  const remote = answering(async (name, args) => {
    if (name === "session.create") {
      const { cwd, permission, model, provider } = fromBinary(CreateSessionSchema, args);
      await Storage.setItem("requested", JSON.stringify({ permission, model, provider }));
      await Storage.setItem("created", JSON.stringify({ node: client.snapshot.nodeId, path: cwd }));
      return new Uint8Array();
    }
    if (name === "git.changes") {
      if (await once("unread"))
        throw new Failure("failed", "git add: exit status 128: index file smaller than expected");
      const files = (await once("cut-short")) ? [{ path: "missing.txt" }] : [];
      return toBinary(ChangesSchema, create(ChangesSchema, { repository: true, files }));
    }
    if (name === "worktree.list") {
      if (await once("hold-list")) {
        await new Promise<void>((resolve) => {
          releaseListing = resolve;
          void Storage.setItem("listing", "waiting");
        });
      }
      if (await once("slow-history")) void history();
      if (await once("slow-list")) await later(1500);
      if (await once("fail-list")) throw new Error("Synthetic listing failure");
      const { path } = fromBinary(ListWorktreesSchema, args);
      if (path === "/laptop/site") return toBinary(WorktreesSchema, create(WorktreesSchema));
      if (made.length && (await once("partial-recovery"))) {
        return toBinary(
          WorktreesSchema,
          create(WorktreesSchema, { branches: made, partial: true }),
        );
      }
      if (path.endsWith("/src")) {
        const partial = await once("partial-list");
        const checkouts = [{ path: "/linked", branch: "main" }];
        if (!partial) checkouts.push({ path: "/linked/feature", branch: "feature" });
        return toBinary(WorktreesSchema, create(WorktreesSchema, { checkouts, partial }));
      }
      return toBinary(
        WorktreesSchema,
        create(WorktreesSchema, {
          checkouts: [
            { path, branch: "feature/open" },
            ...made.map((branch) => ({ path: `/worktrees/${branch}`, branch })),
          ],
          branches,
          main: "main",
          partial: await once("partial-list"),
        }),
      );
    }
    const asked = fromBinary(AddWorktreeSchema, args);
    await Storage.setItem(
      "worktree",
      JSON.stringify({ path: asked.path, branch: asked.branch, from: asked.from }),
    );
    if (await once("competing-checkout")) made.push(asked.branch);
    if (made.includes(asked.branch)) throw new Failure("invalid", "Synthetic branch conflict");
    // Stopped after the branch and before its worktree.
    if (await once("branch-alone")) {
      branches.push(asked.branch);
      throw new Uncertain(new Uint8Array(16), "Synthetic lost link");
    }
    made.push(asked.branch || "vandra/named-by-the-node");
    await count("worktrees-made");
    // The link is lost with the answer, and the query asked again by itself.
    if (await once("lose-answer")) throw new Uncertain(new Uint8Array(16), "Synthetic lost link");
    return toBinary(
      CheckoutSchema,
      create(CheckoutSchema, { path: `/worktrees/${asked.branch}`, branch: asked.branch }),
    );
  }) as unknown as Remote;
  client.worktrees.attach(remote, "laptop");
  // The app comes back from one key to the other; a notification is pressed.
  let back: Promise<void> | undefined;
  let over = () => {};
  client.resumed = () => back;
  keymap.bind(
    {
      "mod+shift+1": () => {
        back = new Promise((resolve) => {
          over = resolve;
        });
      },
      "mod+shift+2": () => {
        back = undefined;
        over();
      },
      "mod+shift+3": () => pressNotice("synthetic/laptop/first"),
      "mod+shift+4": () => releaseListing?.(),
      "mod+shift+5": () => void client.selectNode("server"),
      "mod+shift+6": () => releaseFiles?.(),
      "mod+shift+7": () => releaseProject?.(),
    },
    { when: "always", overFocused: true },
  );
  client.selectNode = async (node) => {
    if (node === client.snapshot.nodeId) return;
    if (back) throw new Error("The Node selection is changing. Try again.");
    await Storage.setItem("switched", node);
    // The device is read before the old machine is left.
    await later((await Storage.getItem("slow-switch")) === node ? 3000 : 400);
    if (await once("fail-switch")) throw new Error("Synthetic switch failure");
    const { nodeId, projects: previous, sessions, sidebarNodes } = client.snapshot;
    const next = machine(node as keyof typeof projects);
    const returning = sidebarNodes.find((entry) => entry.key === node);
    client.worktrees.attach(undefined);
    update({ connected: false, projects: [], sessions: [], agents: [] });
    await later(100);
    client.worktrees.attach(remote, node);
    if (await once("interrupt-switch")) pressNotice("other/laptop/first");
    const source = await Storage.getItem("synthetic-source");
    const empty = source === "default" || source === "synthetic-provider";
    const previousSessions = empty
      ? [
          create(SessionSchema, {
            id: "synthetic-previous",
            agent: agent.id,
            provider: source === "default" ? "" : source,
            model: "synthetic-previous-model",
            permission: "full",
            createdMs: 10n,
          }),
        ]
      : sessions;
    if (empty) {
      client.creation.attach(remote, node);
      client.creation.create = createSession;
    }
    update({
      connected: true,
      agents: empty ? [{ ...agent, providerDialects: ["openai.responses"] }] : [agent],
      providers: empty
        ? [create(ProviderSchema, { id: "synthetic-provider", dialects: ["openai.responses"] })]
        : [],
      ...next,
      sessions: empty ? [] : (returning?.sessions ?? next.sessions),
      sidebarNodes: [
        {
          key: nodeId,
          name: nodeId,
          resource: nodeId,
          projects: previous,
          sessions: previousSessions,
          requests: [],
        },
      ],
    });
  };
  client.projectBranch = async () => "feature/open";
  // The fixture has a fixed history and no live mirrors to release between searches.
  client.machineSearch.hold = () => () => {};
  client.machineSearch.history = new Map([
    [
      "laptop",
      [
        create(PastSessionSchema, { cwd: "/laptop/notes", updatedMs: 10n }),
        create(PastSessionSchema, { cwd: "/laptop/a-long-project-name-for-a-small-window" }),
        create(PastSessionSchema, { cwd: "/linked/feature/src" }),
      ],
    ],
  ]);
  client.listFolders = async (typed, _hidden, node) => {
    const path = typed || `/${node}`;
    await Storage.setItem("browse-start", path);
    return create(DirectoriesSchema, { path, home: `/${node}`, dirs: [{ name: "extra" }] });
  };
  client.addProject = async (path, node = client.snapshot.nodeId) => {
    if (node !== client.snapshot.nodeId) throw new Error("Wrong machine");
    await Storage.setItem("added", `${node}:${path}`);
    if (await once("fail-project")) throw new Error("Synthetic project failure");
    let added = path;
    if (await once("hold-project")) {
      await new Promise<void>((resolve) => {
        releaseProject = resolve;
        void Storage.setItem("resolving", "waiting");
      });
      added = (await Storage.getItem("resolve-to")) || "/laptop/real";
    }
    if (!client.snapshot.projects.some((project) => project.path === added))
      update({ projects: [...client.snapshot.projects, create(ProjectSchema, { path: added })] });
    return added;
  };
  // The outcome of a creation is unknown until it is looked for.
  let creation: CreationSnapshot = {};
  const watching = new Set<(value: CreationSnapshot) => void>();
  const tell = (phase: "uncertain" | "accepted", session: string) => {
    creation = { session, command: { operation: "create", phase } };
    client.creation.snapshot = creation;
    for (const listener of watching) listener(creation);
  };
  client.creation.watch = (listener) => {
    watching.add(listener);
    listener(creation);
    return () => {
      watching.delete(listener);
    };
  };
  client.creation.check = async () => {
    tell("accepted", creation.session!);
    return creation.session;
  };
  let creations = 0;
  client.creation.create = async (path, _agent, settings) => {
    // Named at once, as the client does, before anything is known of it.
    const id = `made-${++creations}`;
    client.creation.snapshot = { session: id };
    if ((await once("reject-once")) || (creations === 2 && (await once("reject-second"))))
      throw new Error("Synthetic creation failure");
    await count("conversations-made");
    const cwd = (await Storage.getItem("creation-cwd")) ?? path;
    update({
      sessions: [
        ...client.snapshot.sessions,
        create(SessionSchema, {
          id,
          title: "Synthetic made",
          agent: "fake",
          cwd,
          checkout: path.startsWith("/worktrees/") ? "/laptop/app" : "",
          createdMs: BigInt(Date.now()),
        }),
      ],
    });
    await Storage.setItem("permission", settings?.permission ?? "");
    await Storage.setItem("created", JSON.stringify({ node: client.snapshot.nodeId, path }));
    if (await once("unknown-creation")) {
      tell("uncertain", id);
      throw new Error("Synthetic unknown outcome");
    }
    return id;
  };
  const session = (id: string) => client.snapshot.sessions.find((entry) => entry.id === id);
  client.latestSession = async (id) => {
    if (await once("no-answer")) throw new Error("Synthetic silence");
    const now = session(id);
    // Used from another device, which this one has not heard of.
    return now && (await once("used-elsewhere")) ? { ...now, turns: 1n } : now;
  };
  client.sendTo = async (id, text, files = [], _steer = false, originNode?: string) => {
    if (originNode !== client.snapshot.nodeId)
      throw new Error(`Unexpected originNode: ${originNode} !== ${client.snapshot.nodeId}`);
    await Storage.setItem("sent-origin", `${originNode}/${id}`);
    await Storage.setItem("sent-files", String(files.length));
    if (id === client.snapshot.selected) {
      await Storage.setItem("sent-in", id);
      update({
        sessions: client.snapshot.sessions.map((entry) =>
          entry.id === id ? { ...entry, turns: 1n, userSent: true } : entry,
        ),
      });
      await Storage.setItem("sent", text);
      return;
    }
    if (await once("reject-message")) throw new Error("Synthetic delivery failure");
    await Storage.setItem("sent-to", id);
    await Storage.setItem("sent", text);
  };
  client.open = (id) => {
    void Storage.setItem("opened", id);
    update({ selected: id });
  };
  return <NativeApp client={client} />;
});
