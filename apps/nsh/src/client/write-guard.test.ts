import {
  clearField,
  clone,
  create,
  type DescFile,
  getExtension,
  setExtension,
  toBinary,
} from "@bufbuild/protobuf";
import { BinaryReader, BinaryWriter, WireType } from "@bufbuild/protobuf/wire";
import {
  DescriptorProtoSchema,
  FieldDescriptorProto_Label,
  FieldDescriptorProto_Type,
  FieldDescriptorProtoSchema,
  type FileDescriptorSet,
  FileDescriptorSetSchema,
  MethodDescriptorProtoSchema,
} from "@bufbuild/protobuf/wkt";
import type { ExtensionLink } from "@openvandra/keywire";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import {
  type CommandOutcome,
  Failure,
  type Remote,
  State,
  Uncertain,
} from "@openvandra/keywire/state";
import {
  AddExitSchema,
  API,
  AppCommands,
  BaseMode,
  declaredMethod,
  declaredSurfaces,
  downloadBrowser,
  encodeShareLink,
  installUpdate,
  MethodKind,
  newId,
  ProviderKind,
  ReachSchema,
  SessionSchema,
  SessionState,
  ShareInvitationSchema,
  ShareLevel,
  ShareLinkSchema,
  saveRouter,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";
import { DeviceCommands } from "./device-commands.ts";
import { ExitClient } from "./exits.ts";
import { ServedInterface } from "./interface.ts";
import { OpenSharedInvite } from "./open-shared.ts";
import { SharingClient } from "./sharing.ts";
import { guardWrites, MISMATCH, SETTING_OPS, UNCONFIRMED, UNUSED_READS } from "./write-guard.ts";

const offer = btoa(
  String.fromCharCode(
    ...toBinary(
      AddExitSchema,
      create(AddExitSchema, { invitePrivate: new Uint8Array(32).fill(7) }),
    ),
  ),
)
  .replaceAll("+", "-")
  .replaceAll("/", "_")
  .replaceAll("=", "");
const ticks = (ms = 5) => new Promise((resolve) => setTimeout(resolve, ms));

// The declarations of a Node of nsh's own interface, as changed.
const files = new Map<string, DescFile>();
const add = (file: DescFile) => {
  if (files.has(file.name)) return;
  files.set(file.name, file);
  file.dependencies.forEach(add);
};
add(API.apiCatalogue.parent.file);
const own = create(FileDescriptorSetSchema, { file: Array.from(files.values(), (f) => f.proto) });
function catalogue(change: (set: FileDescriptorSet) => void = () => {}) {
  const set = clone(FileDescriptorSetSchema, own);
  change(set);
  return toBinary(FileDescriptorSetSchema, set);
}
const message = (set: FileDescriptorSet, name: string) =>
  set.file.flatMap((f) => f.messageType).find((m) => m.name === name)!;
const enumOf = (set: FileDescriptorSet, name: string) =>
  set.file.flatMap((f) => f.enumType).find((e) => e.name === name)!;
const service = (set: FileDescriptorSet) => set.file.flatMap((f) => f.service)[0]!;
function renamed(set: FileDescriptorSet, from: string, to: string) {
  const options = service(set).method.find(
    (m) => getExtension(m.options!, declaredMethod).name === from,
  )!.options!;
  setExtension(options, declaredMethod, {
    ...getExtension(options, declaredMethod),
    name: to,
  });
}

// A 0.2.104-shaped catalogue: missing archive_cascade on SessionCapabilities,
// Update fields 14/15/16, InstallUpdate fields 4/5, archiveLeaf/Reviewed,
// and local agent account fields/enum values.
function catalogue02104() {
  return catalogue((set) => {
    const caps = message(set, "SessionCapabilities");
    caps.field = caps.field.filter((f) => f.name !== "archive_cascade");
    const agent = message(set, "Agent");
    agent.field = agent.field.filter(
      (f) => f.name !== "agent_accounts" && f.name !== "agent_account_switch",
    );
    const provider = message(set, "Provider");
    provider.field = provider.field.filter(
      (f) => !["agent", "account", "state", "restrictions", "account_models"].includes(f.name),
    );
    const saveProvider = message(set, "SaveProvider");
    saveProvider.field = saveProvider.field.filter((f) => f.name !== "agent");
    const kind = enumOf(set, "ProviderKind");
    kind.value = kind.value.filter((v) => v.number !== ProviderKind.AGENT_ACCOUNT);
    const upd = message(set, "Update");
    upd.field = upd.field.filter(
      (f) => !["last_failure", "available_refused", "available_sha256"].includes(f.name),
    );
    const inst = message(set, "InstallUpdate");
    inst.field = inst.field.filter((f) => !["retry_refused", "retry_sha256"].includes(f.name));
    const svc = service(set);
    svc.method = svc.method.filter((m) => {
      const name = m.options ? getExtension(m.options, declaredMethod).name : "";
      return (
        name !== "session.archiveLeaf" &&
        name !== "session.archiveReviewed" &&
        name !== "provider.signIn"
      );
    });
  });
}

// node is a fake Remote whose requests are counted.
function node(kind: "same" | "old" | "silent" | Uint8Array) {
  const sent: string[] = [];
  let state = "waiting";
  const watchers = new Set<(state: string) => void>();
  let asked = 0;
  let answer: (cause?: Error) => void = () => {};
  const remote = {
    watch: (f: (state: string) => void) => {
      watchers.add(f);
      f(state);
      return () => {
        watchers.delete(f);
      };
    },
    watchPending: () => () => {},
    mirror: () => ({ synced: false, size: 0, get: () => undefined, close() {}, rows: () => [] }),
    query: (name: string) => {
      if (name === "api.catalogue") asked++;
      else sent.push(name);
      if (kind === "old") return Promise.reject(new Failure("not_found", `no query named ${name}`));
      if (name === "api.catalogue") {
        if (kind === "same") return Promise.resolve(catalogue());
        if (kind !== "silent") return Promise.resolve(kind);
        return new Promise<Uint8Array>((resolve, reject) => {
          answer = (cause) => (cause ? reject(cause) : resolve(catalogue()));
        });
      }
      return Promise.resolve(new Uint8Array());
    },
    command: async (name: string): Promise<CommandOutcome> => {
      sent.push(name);
      return name === "turn.cancel" && kind === "old"
        ? { accepted: false, code: "unknown_command", message: `no command named ${name}` }
        : { accepted: true };
    },
    openChannel: async (name: string) => {
      sent.push(name);
    },
    close() {},
  };
  return {
    remote: remote as unknown as Remote,
    sent,
    asked: () => asked,
    answer: (cause?: Error) => answer(cause),
    go: (next: "connected" | "waiting") => {
      state = next;
      for (const watcher of [...watchers]) watcher(next);
    },
  };
}

// Minimal keywire state wire-protocol responder for real Remote tests (zero
// private keywire imports): speaks Envelope v1 info, query, and command.
function frameEnvelope(bodyField: number, bodyBytes: Uint8Array): Uint8Array {
  const env = new BinaryWriter()
    .tag(1, WireType.Varint)
    .uint32(1)
    .tag(bodyField, WireType.LengthDelimited)
    .bytes(bodyBytes)
    .finish();
  const out = new Uint8Array(4 + env.length);
  new DataView(out.buffer).setUint32(0, env.length);
  out.set(env, 4);
  return out;
}

function infoResultBytes(epochByte: number): Uint8Array {
  // The full catalogue and its descriptors exceed the minimum 64 KiB frame.
  // Keywire checks the negotiated reply size even for a simulated peer.
  const epoch = new Uint8Array(16).fill(epochByte);
  return new BinaryWriter()
    .tag(1, WireType.Varint)
    .uint32(1)
    .tag(2, WireType.Varint)
    .uint64(512 * 1024)
    .tag(3, WireType.LengthDelimited)
    .bytes(epoch)
    .tag(4, WireType.Varint)
    .uint64(300_000)
    .tag(5, WireType.Varint)
    .uint64(1024)
    .tag(6, WireType.Varint)
    .uint64(256)
    .tag(7, WireType.Varint)
    .uint64(1024 * 1024)
    .tag(8, WireType.Varint)
    .uint64(1024 * 1024)
    .tag(9, WireType.Varint)
    .uint64(256)
    .tag(10, WireType.Varint)
    .uint64(1024 * 1024)
    .tag(11, WireType.Varint)
    .uint64(1024 * 1024)
    .tag(12, WireType.Varint)
    .uint64(4 * 1024 * 1024)
    .tag(13, WireType.Varint)
    .uint64(1024 * 1024)
    .tag(14, WireType.Varint)
    .uint64(16 * 1024 * 1024)
    .tag(15, WireType.Varint)
    .uint64(64 * 1024)
    .finish();
}

function decodeRequest(frame: Uint8Array): { kind: "info" | "query" | "command"; name: string } {
  const size = new DataView(frame.buffer, frame.byteOffset, frame.byteLength).getUint32(0);
  const env = new BinaryReader(frame.subarray(4, 4 + size));
  while (env.pos < env.len) {
    const [field, wire] = env.tag();
    if (field === 2) return { kind: "info", name: "" };
    if (field === 6 && wire === WireType.LengthDelimited) {
      const cmd = new BinaryReader(env.bytes());
      let name = "";
      while (cmd.pos < cmd.len) {
        const [f, w] = cmd.tag();
        if (f === 2 && w === WireType.LengthDelimited) name = cmd.string();
        else cmd.skip(w);
      }
      return { kind: "command", name };
    }
    if (field === 7 && wire === WireType.LengthDelimited) {
      const q = new BinaryReader(env.bytes());
      let name = "";
      while (q.pos < q.len) {
        const [f, w] = q.tag();
        if (f === 1 && w === WireType.LengthDelimited) name = q.string();
        else q.skip(w);
      }
      return { kind: "query", name };
    }
    env.skip(wire);
  }
  throw new Error("unexpected envelope");
}

function fakeExtensionLink(
  peer: Uint8Array,
  opts: {
    epoch: number;
    catalogue: Uint8Array;
    overdue?: () => boolean;
    holdQuery?: () => Promise<void>;
    /** Takes commands and answers none. */
    silent?: boolean;
  },
) {
  const commands: string[] = [];
  let queries = 0;
  const ext = {
    peer,
    overdue: opts.overdue,
    openStream() {
      const chunks: Uint8Array[] = [];
      let waiter: ((v: Uint8Array | null) => void) | undefined;
      let closed = false;
      let removed = false;
      const removedListeners: (() => void)[] = [];
      const markRemoved = () => {
        if (removed) return;
        removed = true;
        for (const fn of removedListeners.splice(0)) fn();
      };
      const push = (data: Uint8Array) => {
        if (waiter) {
          const w = waiter;
          waiter = undefined;
          w(data);
        } else {
          chunks.push(data);
        }
      };
      return {
        get removed() {
          return removed;
        },
        onRemoved(fn: () => void) {
          if (removed) fn();
          else removedListeners.push(fn);
        },
        setWriteCompression() {},
        async write(data: Uint8Array) {
          const req = decodeRequest(data);
          if (req.kind === "info") {
            push(frameEnvelope(20, infoResultBytes(opts.epoch)));
          } else if (req.kind === "query") {
            queries++;
            if (opts.holdQuery) await opts.holdQuery();
            // An empty answer is written as no field at all: keywire takes no
            // other form of it.
            const body =
              req.name === "api.catalogue"
                ? new BinaryWriter().tag(1, WireType.LengthDelimited).bytes(opts.catalogue).finish()
                : new Uint8Array();
            push(frameEnvelope(24, body));
          } else if (req.kind === "command") {
            commands.push(req.name);
            if (opts.silent) return;
            const accepted = new BinaryWriter().finish();
            const body = new BinaryWriter()
              .tag(1, WireType.LengthDelimited)
              .bytes(accepted)
              .finish();
            push(frameEnvelope(23, body));
          }
        },
        read() {
          if (chunks.length) return Promise.resolve(chunks.shift()!);
          if (closed) return Promise.resolve(null);
          return new Promise<Uint8Array | null>((resolve) => {
            waiter = resolve;
          });
        },
        closeWrite() {
          return Promise.resolve();
        },
        reset() {
          closed = true;
          markRemoved();
          if (waiter) {
            const w = waiter;
            waiter = undefined;
            w(null);
          }
        },
      };
    },
  };
  return {
    ext: ext as unknown as ExtensionLink,
    commands,
    queries: () => queries,
  };
}

// Registered nsh setting writes (subset exercised together).
async function registeredSettings(remote: Remote) {
  const commands = new AppCommands(remote);
  const provider = {
    id: "p",
    name: "P",
    kind: ProviderKind.ENDPOINT,
    dialects: [],
    secret: "",
    models: {},
    local: true,
    noKey: true,
  };
  const outcomes = await Promise.all([
    remote.command("agent.add"),
    remote.command("agent.install"),
    remote.command("agent.update"),
    saveRouter(remote, "sticky", true),
    commands.saveProvider(provider),
    commands.deleteProvider("p", { updatedMs: 0n, keyVersion: "" } as never),
    commands.renameDevice("k", "K"),
    commands.revokeDevice("k"),
    commands.keepDevice("k"),
    commands.answerPairing("a", true),
    commands.removeProject("/tmp/synthetic"),
    remote.command("voice.save"),
    remote.command("exit.add", new Uint8Array()),
    remote.command("exit.offer", new Uint8Array()),
    remote.command("exit.remove", new Uint8Array()),
    remote.command("exit.revoke", new Uint8Array()),
    remote.command("exit.setParticipation", new Uint8Array()),
    remote.command("relay.set", new Uint8Array()),
    remote.command("node.setHttps", new Uint8Array()),
    remote.command("node.setLan", new Uint8Array()),
    remote.command("admission.setPassword", new Uint8Array()),
    remote.command("admission.configure", new Uint8Array()),
    remote.command("share.invite", new Uint8Array()),
    remote.command("share.revoke", new Uint8Array()),
    remote.command("share.join", new Uint8Array()),
    remote.command("network.rename", new Uint8Array()),
    remote.command("bridge.open", new Uint8Array()),
    remote.command("browser.download", new Uint8Array()),
  ]);
  return new Set(outcomes.map((outcome) => (outcome.accepted ? "sent" : outcome.message)));
}

test("a Node without catalogue gets no settings, still gets messages", async () => {
  const { remote, sent, asked, go } = node("old");
  const guard = guardWrites(remote);
  guard.want("settings", true);
  go("connected");
  await ticks();
  expect(guard.writes).toBe("refused");
  const exits = new ExitClient();
  exits.attach(remote);
  await expect(exits.add(offer, [])).rejects.toThrow(MISMATCH);
  await expect(exits.add(offer, ["192.0.2.1:9"])).rejects.toThrow(MISMATCH);
  expect([...(await registeredSettings(remote))]).toEqual([MISMATCH]);
  expect(sent).toEqual([]);
  // It said it has none to declare: that is not asked again.
  expect(asked()).toBe(1);

  const commands = new AppCommands(remote);
  expect((await commands.send("s", "hello")).accepted).toBe(true);
  expect((await commands.createSession("s", "", "/tmp/synthetic", "agent")).accepted).toBe(true);
  expect((await commands.addProject("/tmp/synthetic")).accepted).toBe(true);
  // What it no longer serves says why, and keeps its code.
  expect(await commands.cancel("s")).toEqual({
    accepted: false,
    code: "unknown_command",
    message: MISMATCH,
  });
  const cause = await remote.query("worktree.list", new Uint8Array()).catch((e: Failure) => e);
  expect([(cause as Failure).code, (cause as Failure).message]).toEqual(["not_found", MISMATCH]);
  expect(sent).toEqual([
    "session.send",
    "session.create",
    "project.add",
    "turn.cancel",
    "worktree.list",
  ]);
});

test("missing plugin.configure blocks just that write and still allows outcome checks", async () => {
  const { remote, sent, go } = node(
    catalogue((set) => renamed(set, "plugin.configure", "plugin.other")),
  );
  const guard = guardWrites(remote);
  guard.want("plugins", true);
  go("connected");
  expect(await remote.command("plugin.configure")).toEqual({
    accepted: false,
    code: "interface",
    message: MISMATCH,
  });
  expect(guard.status(["plugin.configure"])).toBe("refused");
  expect(guard.status(["node.setLan"])).toBe("allowed");
  await remote.query("plugin.op", new Uint8Array());
  expect(sent).toEqual(["plugin.op"]);
});

test("unregistered writes and write-semantic queries are refused on a matching Node", async () => {
  const { remote, sent, go } = node("same");
  const guard = guardWrites(remote);
  go("connected");
  // Registered writes succeed.
  expect([...(await registeredSettings(remote))]).toEqual(["sent"]);
  expect(guard.writes).toBe("allowed");
  sent.length = 0;

  // Unregistered commands and channels are always refused (Rule 1).
  for (const name of [
    "node.rename",
    "agent.configure",
    "agent.remove",
    "token.create",
    "a.setting.not.known.here",
  ]) {
    expect(SETTING_OPS.has(name)).toBe(false);
    const outcome = await remote.command(name, new Uint8Array());
    expect(outcome).toEqual({ accepted: false, code: "interface", message: MISMATCH });
  }
  await expect(remote.openChannel("agent.signIn", new Uint8Array(), {})).rejects.toThrow(MISMATCH);

  // Write-semantic queries excluded from READ_QUERIES (and not in SETTING_OPS) are refused (Rule 4).
  for (const name of [
    "plugin.forwardOp",
    "provider.cleanup",
    "session.act",
    "session.archiveAct",
    "consensus.recv",
    "relay.changed",
    "a.query.not.known.here",
  ]) {
    await expect(remote.query(name, new Uint8Array())).rejects.toThrow(MISMATCH);
  }
  expect(sent).toEqual([]);
});

test("per-operation isolation: one changed dependency only blocks its own operations", async () => {
  const { remote, sent, go } = node(catalogue((set) => renamed(set, "relay.list", "relay.all")));
  const guard = guardWrites(remote);
  guard.want("settings", true);
  go("connected");
  await ticks();
  // Overall status is refused because relay.set/device.invite/share.invite need relay.list.
  expect(guard.status(["relay.set"])).toBe("refused");
  expect(guard.status(["device.invite"])).toBe("refused");
  expect(guard.status(["share.invite"])).toBe("refused");
  // Unrelated pages stay allowed.
  expect(guard.status(["node.setLan"])).toBe("allowed");
  expect(guard.status(["voice.save", "voice.remove"])).toBe("allowed");

  expect(await remote.command("relay.set", new Uint8Array())).toEqual({
    accepted: false,
    code: "interface",
    message: MISMATCH,
  });
  expect((await remote.command("node.setLan", new Uint8Array())).accepted).toBe(true);
  expect(sent).toEqual(["node.setLan"]);
});

test("0.2.104 compatibility: unused reads and per-request payload checks", async () => {
  const { remote, sent, go } = node(catalogue02104());
  const guard = guardWrites(remote);
  guard.want("settings", true);
  go("connected");
  await ticks();
  // A missing sign-in channel must not block the older settings.
  expect(guard.status(["provider.signIn"])).toBe("refused");
  for (const op of [
    "provider.save",
    "provider.delete",
    "agent.setOwn",
    "childDefaults.save",
    "project.setChildDefaults",
    "bridge.open",
    "exit.offer",
    "exit.revoke",
    "exit.setParticipation",
    "node.checkUpdate",
    "node.setUpdate",
    "node.installUpdate",
  ]) {
    expect(guard.status([op])).toBe("allowed");
  }
  // installUpdate without retrySha256 succeeds on 0.2.104.
  await installUpdate(remote, false).catch(() => {});
  expect(sent).toEqual(["node.installUpdate"]);

  // installUpdate WITH retrySha256 fills fields #4/#5 missing on 0.2.104 -> refused!
  sent.length = 0;
  await expect(installUpdate(remote, false, "deadbeef")).rejects.toThrow(MISMATCH);
  expect(sent).toEqual([]);

  // Saving an AGENT_ACCOUNT on an old Node without AGENT_ACCOUNT is refused,
  // while saving an ordinary ENDPOINT stays allowed.
  const commands = new AppCommands(remote);
  expect(
    await commands.saveProvider({
      id: "acct-old",
      name: "Work",
      kind: ProviderKind.AGENT_ACCOUNT,
      dialects: [],
      secret: "",
      models: {},
      local: true,
      noKey: true,
    }),
  ).toEqual({ accepted: false, code: "interface", message: MISMATCH });
  expect(
    (
      await commands.saveProvider({
        id: "ep-old",
        name: "Relay",
        kind: ProviderKind.ENDPOINT,
        dialects: [],
        secret: "",
        models: {},
        local: true,
        noKey: true,
      })
    ).accepted,
  ).toBe(true);
});

test("read-direction missing field outside UNUSED_READS is refused", async () => {
  const { remote, sent, go } = node(
    catalogue((set) => {
      // Remove a field NOT in UNUSED_READS from Update.
      const upd = message(set, "Update");
      upd.field = upd.field.filter((f) => f.name !== "available");
    }),
  );
  const guard = guardWrites(remote);
  guard.want("settings", true);
  go("connected");
  await ticks();
  expect(guard.status(["node.checkUpdate"])).toBe("refused");
  expect(await remote.command("node.checkUpdate", new Uint8Array())).toEqual({
    accepted: false,
    code: "interface",
    message: MISMATCH,
  });
  expect(sent).toEqual([]);
});

test("send-direction nested missing field and enum value are refused when set", async () => {
  const { remote, sent, go } = node(
    catalogue((set) => {
      // Remove nested ManualTarget.mode and ProviderKind.BRIDGE on Node.
      const manual = message(set, "ManualTarget");
      manual.field = manual.field.filter((f) => f.name !== "mode");
      const kind = enumOf(set, "ProviderKind");
      kind.value = kind.value.filter((v) => v.number !== ProviderKind.BRIDGE);
    }),
  );
  guardWrites(remote);
  go("connected");
  const commands = new AppCommands(remote);
  // Populated nested field missing on Node -> refused.
  const nestedOutcome = await commands.saveProvider({
    id: "p1",
    name: "Synthetic",
    kind: ProviderKind.ENDPOINT,
    target: {
      target: {
        case: "manual",
        value: { baseUrl: "http://127.0.0.1:9/v1", mode: BaseMode.CHECKED },
      },
    } as never,
    dialects: ["openai.responses"],
    secret: "",
    models: {},
    local: true,
    noKey: true,
  });
  expect(nestedOutcome).toEqual({ accepted: false, code: "interface", message: MISMATCH });
  // Populated enum value missing on Node -> refused.
  const enumOutcome = await commands.saveProvider({
    id: "p2",
    name: "Synthetic",
    kind: ProviderKind.BRIDGE,
    dialects: [],
    secret: "",
    models: {},
    local: true,
    noKey: true,
  });
  expect(enumOutcome).toEqual({ accepted: false, code: "interface", message: MISMATCH });
  expect(sent).toEqual([]);
});

test("extra Node fields/enums refused on overwrites, allowed on single-field writes", async () => {
  const { remote, sent, go } = node(
    catalogue((set) => {
      const save = message(set, "SaveProvider");
      save.field.push({ ...save.field[0]!, name: "future_field", number: 999 });
      const lan = message(set, "SetLan");
      lan.field.push({ ...lan.field[0]!, name: "future_flag", number: 999 });
      const kind = enumOf(set, "VoiceEngineKind");
      kind.value.push({ ...kind.value[0]!, name: "VOICE_ENGINE_KIND_FUTURE", number: 99 });
    }),
  );
  const guard = guardWrites(remote);
  guard.want("settings", true);
  go("connected");
  await ticks();
  // Whole-object overwrites refuse extra fields and extra enum values.
  expect(guard.status(["provider.save"])).toBe("refused");
  expect(guard.status(["voice.save"])).toBe("refused");
  expect(await remote.command("provider.save", new Uint8Array())).toEqual({
    accepted: false,
    code: "interface",
    message: MISMATCH,
  });
  expect(await remote.command("voice.save", new Uint8Array())).toEqual({
    accepted: false,
    code: "interface",
    message: MISMATCH,
  });
  // Single-field write allows extra fields on Node.
  expect(guard.status(["node.setLan"])).toBe("allowed");
  expect((await remote.command("node.setLan", new Uint8Array())).accepted).toBe(true);
  expect(sent).toEqual(["node.setLan"]);
});

test("metadata checks: proto3Optional, oneof group, and surface prefix are refused", () => {
  // proto3Optional changed on SetAgentOwn.off
  const optChanged = new ServedInterface(
    catalogue((set) => {
      const field = message(set, "SetAgentOwn").field.find((f) => f.name === "off")!;
      field.proto3Optional = !field.proto3Optional;
    }),
  );
  expect(optChanged.takes("agent.setOwn")).toBe(false);

  // oneof group changed on ProviderTarget.manual
  const oneofChanged = new ServedInterface(
    catalogue((set) => {
      const msg = message(set, "ProviderTarget");
      const field = msg.field.find((f) => f.name === "manual")!;
      clearField(field, FieldDescriptorProtoSchema.field.oneofIndex);
    }),
  );
  expect(oneofChanged.takes("provider.save")).toBe(false);

  // surface prefix changed on devices
  const prefixChanged = new ServedInterface(
    catalogue((set) => {
      const options = service(set).options!;
      const surfaces = getExtension(options, declaredSurfaces);
      const devices = surfaces.find((s) => s.name === "devices")!;
      devices.prefix = !devices.prefix;
      setExtension(options, declaredSurfaces, surfaces);
    }),
  );
  expect(prefixChanged.shows("devices")).toBe(false);
});

test("recursive message comparison does not poison cache with true", () => {
  // Build a genuine mutual cycle: CyclicA -> CyclicB -> CyclicA, where CyclicA
  // also carries field `tag` that mismatches on the Node. Checking CyclicA
  // first visits CyclicB through the back-edge; CyclicB must NOT be cached as
  // true so a subsequent check of CyclicB still sees CyclicA's mismatch.
  const makeCyclic = (mutate?: (set: FileDescriptorSet) => void) =>
    catalogue((set) => {
      const appFile = set.file.find((f) => f.messageType.some((m) => m.name === "Provider"))!;
      appFile.messageType.push(
        create(DescriptorProtoSchema, {
          name: "CyclicA",
          field: [
            create(FieldDescriptorProtoSchema, {
              name: "b",
              number: 1,
              label: FieldDescriptorProto_Label.OPTIONAL,
              type: FieldDescriptorProto_Type.MESSAGE,
              typeName: ".vandra.app.v1.CyclicB",
            }),
            create(FieldDescriptorProtoSchema, {
              name: "tag",
              number: 2,
              label: FieldDescriptorProto_Label.OPTIONAL,
              type: FieldDescriptorProto_Type.STRING,
            }),
          ],
        }),
        create(DescriptorProtoSchema, {
          name: "CyclicB",
          field: [
            create(FieldDescriptorProtoSchema, {
              name: "a",
              number: 1,
              label: FieldDescriptorProto_Label.OPTIONAL,
              type: FieldDescriptorProto_Type.MESSAGE,
              typeName: ".vandra.app.v1.CyclicA",
            }),
          ],
        }),
      );
      const svc = service(set);
      const surfaces = getExtension(svc.options!, declaredSurfaces);
      const sampleSurface = surfaces[0]!;
      surfaces.push(
        { ...sampleSurface, name: "cyclic-a", prefix: false, row: "vandra.app.v1.CyclicA" },
        { ...sampleSurface, name: "cyclic-b", prefix: false, row: "vandra.app.v1.CyclicB" },
      );
      setExtension(svc.options!, declaredSurfaces, surfaces);
      const addMethod = (rpcName: string, methodName: string, typeName: string) => {
        const m = clone(MethodDescriptorProtoSchema, svc.method[0]!);
        m.name = rpcName;
        m.inputType = typeName;
        m.outputType = typeName;
        setExtension(m.options!, declaredMethod, {
          ...getExtension(m.options!, declaredMethod),
          name: methodName,
          kind: MethodKind.COMMAND,
          frames: "",
        });
        svc.method.push(m);
      };
      addMethod("CyclicAOp", "cyclic.a", ".vandra.app.v1.CyclicA");
      addMethod("CyclicBOp", "cyclic.b", ".vandra.app.v1.CyclicB");
      mutate?.(set);
    });

  const mineBytes = makeCyclic();
  const matching = new ServedInterface(mineBytes, mineBytes);
  expect(matching.shows("cyclic-a")).toBe(true);
  expect(matching.shows("cyclic-b")).toBe(true);
  expect(matching.takes("cyclic.a")).toBe(true);
  expect(matching.takes("cyclic.b")).toBe(true);

  const theirsBytes = makeCyclic((set) => {
    const a = message(set, "CyclicA");
    a.field.find((f) => f.name === "tag")!.type = FieldDescriptorProto_Type.INT32;
  });
  const mismatched = new ServedInterface(theirsBytes, mineBytes);
  // Read direction: check A first (traverses B -> A cycle), then check B directly.
  expect(mismatched.shows("cyclic-a")).toBe(false);
  expect(mismatched.shows("cyclic-b")).toBe(false);
  // Input-schema direction: same cycle must not poison CyclicB with true.
  expect(mismatched.takes("cyclic.a")).toBe(false);
  expect(mismatched.takes("cyclic.b")).toBe(false);

  expect(UNUSED_READS.length).toBeGreaterThan(0);
  for (const entry of UNUSED_READS) {
    expect(entry.field.startsWith(".")).toBe(true);
    expect(entry.why.length).toBeGreaterThan(0);
  }
});

test("browser.download is guarded; request.answer guarded only with remember=true", async () => {
  const { remote, sent, go } = node(
    catalogue((set) => {
      // Break start-settings surface and browser surface.
      const options = service(set).options!;
      setExtension(
        options,
        declaredSurfaces,
        getExtension(options, declaredSurfaces).filter(
          (s) => s.name !== "start-settings" && s.name !== "browser",
        ),
      );
    }),
  );
  guardWrites(remote);
  go("connected");
  const commands = new AppCommands(remote);
  // browser.download is now guarded (removed from OPEN).
  await expect(downloadBrowser(remote)).rejects.toThrow(MISMATCH);
  // request.answer with remember=false stays OPEN.
  expect((await commands.answer("req-1", "allow")).accepted).toBe(true);
  expect(
    (await commands.answerStart("req-2", { agent: "a", model: "", effort: "" }, false)).accepted,
  ).toBe(true);
  // request.answer with remember=true is guarded and refused here!
  expect(await commands.answerStart("req-3", { agent: "a", model: "", effort: "" }, true)).toEqual({
    accepted: false,
    code: "interface",
    message: MISMATCH,
  });
  expect(sent).toEqual(["request.answer", "request.answer"]);
});

test("accepting a share checks share.join on own Node before dialing sharer", async () => {
  const { remote, go } = node("old");
  guardWrites(remote);
  go("connected");
  const link = encodeShareLink(
    create(ShareLinkSchema, {
      invite: new Uint8Array(64).fill(1),
      inviteSeed: new Uint8Array(32).fill(2),
      reach: {
        network: new Uint8Array(32).fill(3),
        nodeKey: new Uint8Array(32).fill(4),
        endpoints: ["ws://127.0.0.1:1"],
        relays: [],
      },
    }),
  );
  // Bypass signature verification in constructor to exercise OpenSharedInvite.open preflight.
  const opening = Object.create(OpenSharedInvite.prototype) as OpenSharedInvite;
  Object.defineProperty(opening, "view", {
    value: {
      id: "01",
      link: { invite: new Uint8Array(1), inviteSeed: new Uint8Array(32), reach: { endpoints: [] } },
      token: { shareId: new Uint8Array(16) },
      grant: { level: ShareLevel.VIEW },
    },
  });
  let touchedDevice = false;
  const fakeDevice = {
    get roster() {
      touchedDevice = true;
      return undefined;
    },
  };
  await expect(
    opening.open(fakeDevice as never, remote, new AbortController().signal),
  ).rejects.toThrow(MISMATCH);
  expect(touchedDevice).toBe(false);
  expect(link.length).toBeGreaterThan(0);
});

test("accepting a share sends populated AddShared payload in preflight before touching sharer", async () => {
  // Node keeps share.join, AddShared, and Reach, but lacks Reach.endpoints.
  // A payload-less preflight would wrongly pass and redeem the remote invite.
  const { remote, sent, go } = node(
    catalogue((set) => {
      const reach = message(set, "Reach");
      reach.field = reach.field.filter((f) => f.name !== "endpoints");
    }),
  );
  guardWrites(remote);
  go("connected");
  const opening = Object.create(OpenSharedInvite.prototype) as OpenSharedInvite;
  Object.defineProperty(opening, "view", {
    value: {
      id: "01",
      link: {
        invite: new Uint8Array(64).fill(1),
        inviteSeed: new Uint8Array(32).fill(2),
        reach: create(ReachSchema, {
          network: new Uint8Array(32).fill(3),
          nodeKey: new Uint8Array(32).fill(4),
          endpoints: ["ws://127.0.0.1:1"],
          relays: [],
        }),
      },
      token: { shareId: new Uint8Array(16) },
      grant: { level: ShareLevel.VIEW },
    },
  });
  let touchedDevice = false;
  const fakeDevice = {
    get roster() {
      touchedDevice = true;
      return undefined;
    },
  };
  await expect(
    opening.open(fakeDevice as never, remote, new AbortController().signal),
  ).rejects.toThrow(MISMATCH);
  expect(touchedDevice).toBe(false);
  expect(sent).toEqual([]);

  // Also verify through the NativeClient.acceptShare() entry point: preflight
  // rejects before KeptDevice.open() is called to redeem the sharer's invite.
  const openState = State.open;
  const openKept = KeptDevice.open;
  const peerKey = new Uint8Array(32).fill(21);
  let keptOpens = 0;
  const fakeClientDevice = {
    node: peerKey,
    network: new Uint8Array(32).fill(22),
    url: undefined,
    keypair: { publicKey: new Uint8Array(32).fill(23) },
    roster: {
      owners: () => [
        {
          noiseKey: peerKey,
          nodeId: new Uint8Array(32).fill(24),
          name: "Synthetic",
          meta: new TextEncoder().encode("linux"),
          relays: [],
          conflict: false,
        },
      ],
      admitted: () => ({ name: "Synthetic" }),
      networkName: () => "Synthetic",
    },
    watchRoster: () => () => {},
    client: () => ({
      watch: () => () => {},
      connect: async () => {},
      close: () => {},
    }),
  };
  const client = new NativeClient(memoryDeviceStore());
  try {
    Object.assign(KeptDevice, {
      open: async () => {
        keptOpens++;
        return fakeClientDevice;
      },
    });
    Object.assign(State, {
      open: async () => ({
        extension: () => ({}),
        node: () => remote,
        close: async () => {},
      }),
    });
    await client.restore();
    go("connected");
    await ticks();
    const opensBeforeAccept = keptOpens;
    await expect(client.acceptShare(opening, new AbortController().signal)).rejects.toThrow(
      MISMATCH,
    );
    expect(keptOpens).toBe(opensBeforeAccept);
    expect(sent).toEqual([]);
  } finally {
    try {
      await client.close();
    } finally {
      Object.assign(State, { open: openState });
      Object.assign(KeptDevice, { open: openKept });
    }
  }
});

test("want registers sources independently, avoids duplicate checking notifications, and stops retries when cleared", async () => {
  const { remote, asked, go } = node("same");
  const guard = guardWrites(remote);
  go("connected");
  await ticks();
  expect(asked()).toBe(0);
  expect(guard.status(["router.save"])).toBe("checking");

  // Registering "router" probes without touching "settings".
  guard.want("router", true);
  await ticks();
  expect(asked()).toBe(1);
  expect(guard.status(["router.save"])).toBe("allowed");

  // Clearing "router" stops future auto-probes on reconnect.
  guard.want("router", false);
  go("waiting");
  go("connected");
  await ticks();
  expect(asked()).toBe(1);
  expect(guard.status(["router.save"])).toBe("checking");

  // Both "settings" and "router" open: closing one does not affect the other.
  guard.want("settings", true);
  guard.want("router", true);
  await ticks();
  expect(asked()).toBe(2);
  guard.want("router", false);
  go("waiting");
  go("connected");
  await ticks();
  expect(asked()).toBe(3);

  guard.want("router", true);
  guard.want("settings", false);
  go("waiting");
  go("connected");
  await ticks();
  expect(asked()).toBe(4);

  // Closing the last remaining source stops auto-probing.
  guard.want("router", false);
  go("waiting");
  go("connected");
  await ticks();
  expect(asked()).toBe(4);

  // Repeated transient failures must NOT re-emit "checking" to watchers, and
  // clearing the source must cancel the retry timer so no more requests fire.
  const flaky = node("silent");
  const flakyGuard = guardWrites(flaky.remote, { retryMs: 25 });
  const events: string[] = [];
  flakyGuard.watch((w) => events.push(w));
  expect(events).toEqual(["checking"]);
  flaky.go("connected");
  flakyGuard.want("router", true);
  await ticks();
  expect(flaky.asked()).toBe(1);
  flaky.answer(new Failure("busy", "Synthetic 1"));
  await ticks(35);
  expect(flaky.asked()).toBe(2);
  flaky.answer(new Failure("busy", "Synthetic 2"));
  await ticks(5);
  // Still only the initial "checking" notification across repeated transient failures.
  expect(events).toEqual(["checking"]);

  // Close the router picker: timer is cancelled and no further requests happen.
  flakyGuard.want("router", false);
  const askedAfterClose = flaky.asked();
  await ticks(80);
  expect(flaky.asked()).toBe(askedAfterClose);
  expect(events).toEqual(["checking"]);

  // Verify NativeClient.wantWrites("router", ...) and showSettings(...) independently.
  const openState = State.open;
  const openKept = KeptDevice.open;
  const fake = node("same");
  const peerKey = new Uint8Array(32).fill(5);
  const fakeClientDevice = {
    node: peerKey,
    network: new Uint8Array(32).fill(6),
    url: undefined,
    keypair: { publicKey: new Uint8Array(32).fill(7) },
    roster: {
      owners: () => [
        {
          noiseKey: peerKey,
          nodeId: new Uint8Array(32).fill(8),
          name: "Synthetic",
          meta: new TextEncoder().encode("linux"),
          relays: [],
          conflict: false,
        },
      ],
      admitted: () => ({ name: "Synthetic" }),
      networkName: () => "Synthetic",
    },
    watchRoster: () => () => {},
    client: () => ({
      watch: () => () => {},
      connect: async () => {},
      close: () => {},
    }),
  };
  const client = new NativeClient(memoryDeviceStore());
  try {
    Object.assign(KeptDevice, { open: async () => fakeClientDevice });
    Object.assign(State, {
      open: async () => ({
        extension: () => ({}),
        node: () => fake.remote,
        close: async () => {},
      }),
    });
    await client.restore();
    fake.go("connected");
    await ticks();
    expect(fake.asked()).toBe(0);
    expect(client.writesFor(["router.save"])).toBe("checking");
    client.wantWrites("router", true);
    await ticks();
    expect(fake.asked()).toBe(1);
    expect(client.writesFor(["router.save"])).toBe("allowed");
    client.showSettings(true);
    client.wantWrites("router", false);
    fake.go("waiting");
    fake.go("connected");
    await ticks();
    expect(fake.asked()).toBe(2);
    client.showSettings(false);
    fake.go("waiting");
    fake.go("connected");
    await ticks();
    expect(fake.asked()).toBe(2);
  } finally {
    try {
      await client.close();
    } finally {
      Object.assign(State, { open: openState });
      Object.assign(KeptDevice, { open: openKept });
    }
  }
});

test("real Remote: silent link switch (connected -> connected) re-probes and refuses", async () => {
  const state = await State.open({ collections: [] });
  try {
    const peer = new Uint8Array(32).fill(9);
    const remote = state.node(peer);
    guardWrites(remote);
    const link1 = fakeExtensionLink(peer, { epoch: 1, catalogue: catalogue() });
    const link2 = fakeExtensionLink(peer, {
      epoch: 2,
      catalogue: catalogue((set) => {
        message(set, "SetLan").field[0]!.type = FieldDescriptorProto_Type.BYTES;
      }),
    });

    remote.linked(link1.ext);
    await ticks(30);
    expect(remote.state).toBe("connected");
    // First write probes link1 and succeeds.
    expect((await remote.command("node.setLan", new Uint8Array())).accepted).toBe(true);
    expect(link1.commands).toEqual(["node.setLan"]);
    expect(link1.queries()).toBe(1);

    // Silent link switch: adopt link2 BEFORE unlinking link1 so remote.state
    // stays "connected" and remote.watch does NOT fire.
    let watchCalls = 0;
    const unwatch = remote.watch(() => watchCalls++);
    watchCalls = 0;
    remote.linked(link2.ext);
    await ticks(30);
    expect(remote.state).toBe("connected");
    expect(watchCalls).toBe(0);

    // Next write detects linkIs() changed, re-probes link2, and refuses it!
    const outcome = await remote.command("node.setLan", new Uint8Array());
    expect(outcome).toEqual({ accepted: false, code: "interface", message: MISMATCH });
    expect(link2.queries()).toBe(1);
    expect(link2.commands).toEqual([]);
    unwatch();
  } finally {
    await state.close();
  }
});

test("real Remote: overdue link refuses immediately without queueing in Outbox", async () => {
  const state = await State.open({ collections: [] });
  try {
    const peer = new Uint8Array(32).fill(11);
    const remote = state.node(peer);
    guardWrites(remote);
    let isOverdue = false;
    const link1 = fakeExtensionLink(peer, {
      epoch: 1,
      catalogue: catalogue(),
      overdue: () => isOverdue,
    });
    remote.linked(link1.ext);
    await ticks(30);
    expect((await remote.command("node.setLan", new Uint8Array())).accepted).toBe(true);

    // Link goes overdue: nextLink(aborted) returns undefined -> refused without
    // entering Outbox.
    isOverdue = true;
    const outcome = await remote.command("node.setLan", new Uint8Array());
    expect(outcome).toEqual({ accepted: false, code: "interface", message: UNCONFIRMED });
    expect(remote.pendingCommands()).toEqual([]);
  } finally {
    await state.close();
  }
});

test("real Remote: disconnect withdraws an unsent setting write before next link", async () => {
  const state = await State.open({ collections: [] });
  try {
    const peer = new Uint8Array(32).fill(12);
    const remote = state.node(peer);
    guardWrites(remote);
    const link1 = fakeExtensionLink(peer, { epoch: 1, catalogue: catalogue() });
    const link2 = fakeExtensionLink(peer, {
      epoch: 2,
      catalogue: catalogue((set) => {
        message(set, "SetLan").field[0]!.type = FieldDescriptorProto_Type.BYTES;
      }),
    });
    remote.linked(link1.ext);
    await ticks(30);
    // Warm the probe on link1 so the next command enters Outbox immediately.
    expect((await remote.command("node.setLan", new Uint8Array())).accepted).toBe(true);

    // Hold the next Outbox command unsent via a watchPending watcher while we
    // drop link1; WriteGuard must abort & withdraw it before link2 adopts.
    let releaseWatcher!: () => void;
    let held = false;
    const unwatchPending = remote.watchPending(async (pending) => {
      if (pending.some((p) => p.name === "network.rename") && !held) {
        held = true;
        await new Promise<void>((resolve) => {
          releaseWatcher = resolve;
        });
      }
    });
    await ticks(10);

    const pendingWrite = remote.command("network.rename", new Uint8Array());
    await ticks(10);
    expect(held).toBe(true);
    expect(link1.commands).toEqual(["node.setLan"]);

    // Drop link1 -> state becomes "waiting" -> guard aborts & withdraws command.
    remote.unlinked(link1.ext);
    releaseWatcher();
    const outcome = await pendingWrite;
    expect(outcome).toEqual({ accepted: false, code: "interface", message: UNCONFIRMED });
    expect(remote.pendingCommands()).toEqual([]);

    // Now link2 (incompatible) connects -> zero commands sent on link2!
    remote.linked(link2.ext);
    await ticks(30);
    expect(link2.commands).toEqual([]);
    unwatchPending();
  } finally {
    await state.close();
  }
});

test("real Remote: a write that was sent and lost its link is uncertain, not refused", async () => {
  const state = await State.open({ collections: [] });
  try {
    const peer = new Uint8Array(32).fill(26);
    const remote = state.node(peer);
    guardWrites(remote);
    const link = fakeExtensionLink(peer, { epoch: 1, catalogue: catalogue(), silent: true });
    remote.linked(link.ext);
    await ticks(30);
    const devices = new DeviceCommands(() => {});
    const revoking = devices
      .run("node", "device", "revoke", () => new AppCommands(remote).revokeDevice("device"))
      .catch((cause) => cause);
    await ticks(30);
    expect(link.commands).toEqual(["device.revoke"]);
    remote.unlinked(link.ext);
    expect((await revoking) instanceof Uncertain).toBe(true);
    expect(devices.snapshot("node").get("device")?.phase).toBe("uncertain");
  } finally {
    await state.close();
  }
});

test("real Remote: a share the Node did not answer for is checked, not made twice", async () => {
  const state = await State.open({ collections: [] });
  try {
    const peer = new Uint8Array(32).fill(27);
    const remote = state.node(peer);
    guardWrites(remote);
    const link1 = fakeExtensionLink(peer, { epoch: 1, catalogue: catalogue(), silent: true });
    const link2 = fakeExtensionLink(peer, { epoch: 1, catalogue: catalogue(), silent: true });
    remote.linked(link1.ext);
    await ticks(30);
    const sharing = new SharingClient();
    sharing.attach(remote, "node", create(ReachSchema), "https://node.example");
    const share = () =>
      sharing
        .create("session", "Synthetic", [], {
          level: ShareLevel.VIEW,
          expiresMs: 0n,
          scope: { kind: "whole" },
          review: false,
        })
        .catch((cause) => cause);
    const making = share();
    // Its invite key is made first, which takes this engine a while.
    for (let i = 0; i < 400 && !link1.commands.length; i++) await ticks();
    expect(sharing.snapshot.error).toBe("");
    expect(link1.commands).toEqual(["share.invite"]);
    remote.unlinked(link1.ext);
    expect((await making) instanceof Uncertain).toBe(true);
    expect(sharing.unconfirmed("session")).toBe(true);

    remote.linked(link2.ext);
    await ticks(30);
    expect(String(await share())).toContain("Check the share made before first.");
    expect(link2.commands).toEqual([]);

    const status = { epoch: new Uint8Array(16), digest: new Uint8Array(32) };
    const result = toBinary(
      ShareInvitationSchema,
      create(ShareInvitationSchema, { token: Uint8Array.of(9) }),
    );
    remote.outcome = async () => ({ state: "pending", ...status });
    await expect(sharing.checkCreated("session")).rejects.toThrow("still making");
    expect(sharing.unconfirmed("session")).toBe(true);
    remote.outcome = async () => ({ state: "accepted", result, ...status });
    expect(await sharing.checkCreated("session")).toContain("https://node.example/#/share/");
    expect(sharing.unconfirmed("session")).toBe(false);
  } finally {
    await state.close();
  }
});

test("real Remote: transient overdue link retries via timer without sticking unconfirmed", async () => {
  const state = await State.open({ collections: [] });
  try {
    // 1. Settings page open (want(true)) while a connected link goes momentarily overdue.
    const peer1 = new Uint8Array(32).fill(13);
    const remote1 = state.node(peer1);
    const guard1 = guardWrites(remote1, { retryMs: 25 });
    let overdue1 = false;
    const link1 = fakeExtensionLink(peer1, {
      epoch: 1,
      catalogue: catalogue(),
      overdue: () => overdue1,
    });
    remote1.linked(link1.ext);
    await ticks(30);
    expect(remote1.state).toBe("connected");

    // Repeated calls while overdue must coalesce onto one retry timer.
    const events1: string[] = [];
    guard1.watch((w) => events1.push(w));
    overdue1 = true;
    guard1.want("settings", true);
    guard1.want("settings", true);
    await ticks(40);
    expect(guard1.writes).toBe("checking");
    expect(link1.queries()).toBe(0);
    expect(events1).toEqual(["checking"]);

    overdue1 = false;
    for (let i = 0; i < 20 && guard1.writes !== "allowed"; i++) await ticks(15);
    expect(guard1.writes).toBe("allowed");
    expect(link1.queries()).toBe(1);
    expect(events1).toEqual(["checking", "allowed"]);

    // 2. Router picker closed while overdue stops retrying and never probes after recovery.
    const peer2 = new Uint8Array(32).fill(14);
    const remote2 = state.node(peer2);
    const guard2 = guardWrites(remote2, { retryMs: 25 });
    let overdue2 = false;
    const link2 = fakeExtensionLink(peer2, {
      epoch: 2,
      catalogue: catalogue(),
      overdue: () => overdue2,
    });
    remote2.linked(link2.ext);
    await ticks(30);
    expect(remote2.state).toBe("connected");
    overdue2 = true;
    guard2.want("router", true);
    await ticks(10);
    expect(link2.queries()).toBe(0);
    guard2.want("router", false);
    overdue2 = false;
    await ticks(80);
    expect(link2.queries()).toBe(0);
    expect(guard2.writes).toBe("checking");

    // 3. Router picker open during mid-probe silent link switch re-probes the new link.
    const peer3 = new Uint8Array(32).fill(25);
    const remote3 = state.node(peer3);
    const guard3 = guardWrites(remote3, { retryMs: 25 });
    let releaseQuery!: () => void;
    const hold = new Promise<void>((resolve) => {
      releaseQuery = resolve;
    });
    const link3a = fakeExtensionLink(peer3, {
      epoch: 3,
      catalogue: catalogue(),
      holdQuery: () => hold,
    });
    const link3b = fakeExtensionLink(peer3, {
      epoch: 4,
      catalogue: catalogue((set) => {
        message(set, "SetLan").field[0]!.type = FieldDescriptorProto_Type.BYTES;
      }),
    });
    remote3.linked(link3a.ext);
    await ticks(30);
    guard3.want("router", true);
    for (let i = 0; i < 20 && link3a.queries() === 0; i++) await ticks(10);
    expect(link3a.queries()).toBe(1);

    // Silent link switch while link3a's probe is still in flight.
    remote3.linked(link3b.ext);
    await ticks(30);
    releaseQuery();
    for (let i = 0; i < 20 && guard3.writes !== "refused"; i++) await ticks(15);
    expect(guard3.writes).toBe("refused");
    expect(link3b.queries()).toBe(1);
    expect(guard3.status(["node.setLan"])).toBe("refused");
  } finally {
    await state.close();
  }
});

test("a Node whose version is unknown gets no settings and retries next write", async () => {
  const { remote, sent, go, answer } = node("silent");
  const guard = guardWrites(remote);
  expect([...(await registeredSettings(remote))]).toEqual([UNCONFIRMED]);
  go("connected");
  const waiting = registeredSettings(remote);
  await ticks();
  expect(sent).toEqual([]);
  answer(new Failure("busy", "Synthetic"));
  // Transient failure reports UNCONFIRMED and keeps writes in "checking" (not MISMATCH).
  expect([...(await waiting)]).toEqual([UNCONFIRMED]);
  expect(guard.writes).toBe("checking");
  expect(sent).toEqual([]);
  // The next one asks again.
  const renaming = remote.command("network.rename", new Uint8Array());
  await ticks();
  answer();
  expect((await renaming).accepted).toBe(true);
});

test("the client's own Remote is guarded and forget() clears writes", async () => {
  const store = memoryDeviceStore();
  const bytes = (fill: number) => new Uint8Array(32).fill(fill);
  const publicKey = Uint8Array.from(
    "a4e09292b651c278b9772c569f5fa9bb13d906b46ab68c9df9dc2b4409f8a209".match(/../g)!,
    (byte) => Number.parseInt(byte, 16),
  );
  const device = {
    sealed: { kind: "raw-v1" as const, privateKey: bytes(1), publicKey },
    network: bytes(2),
    node: bytes(3),
    url: "",
  };
  let asked = false;
  store.load = async () => {
    const records = asked ? [] : [bytes(4)];
    asked = true;
    return { device, records };
  };
  const client = new NativeClient(store);
  client.snapshot = { ...client.snapshot, phase: "paired" };
  await client.resume();
  expect(client.snapshot.error).toBe("");
  expect(client.snapshot.writes).toBe("checking");
  client.snapshot = { ...client.snapshot, connected: true };
  const late = new Promise<string>((resolve) => setTimeout(() => resolve("still sending"), 2000));
  const renaming = client.renameDevice("k", "K").catch((cause: Error) => cause.message);
  expect(await Promise.race([renaming, late])).toBe(UNCONFIRMED);
  await client.forget();
  expect(client.snapshot.writes).toBeUndefined();
  await client.close();
});

test("archiveSession refuses before sending when listed descendants exist", async () => {
  const client = new NativeClient(memoryDeviceStore());
  const parentId = newId();
  const midId = newId();
  const childId = newId();
  const uri = (id: string) =>
    `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/${id}`;
  client.snapshot = {
    ...client.snapshot,
    sessionsReady: true,
    sessions: [
      create(SessionSchema, { id: parentId, state: SessionState.IDLE }),
      create(SessionSchema, { id: midId, parent: uri(parentId), unlisted: true }),
      create(SessionSchema, { id: childId, parent: uri(midId), state: SessionState.IDLE }),
    ],
  };
  await expect(client.archiveSession(parentId)).rejects.toThrow("child conversations");
  await client.close();
});

test("archiveSession refuses while sessionsReady is false and handles 0.2.104 response differences", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const sent: string[] = [];
  const sessionId = newId();
  const childId = newId();
  const parentUri = `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/${sessionId}`;
  const sessionRow = {
    id: sessionId,
    version: 1n,
    data: toBinary(
      SessionSchema,
      create(SessionSchema, { id: sessionId, state: SessionState.IDLE }),
    ),
    deleted: false,
  };
  const childRow = {
    id: childId,
    version: 1n,
    data: toBinary(
      SessionSchema,
      create(SessionSchema, { id: childId, parent: parentUri, state: SessionState.IDLE }),
    ),
    deleted: false,
  };
  let currentRows = [sessionRow];
  let sessionsSynced = false;
  let onSessionsChange:
    | ((changes: { upserted: (typeof sessionRow)[]; removed: string[] }) => void)
    | undefined;
  let nextArchiveOutcome: CommandOutcome = { accepted: true, result: new Uint8Array() };
  const watchers = new Set<(state: string) => void>();
  const fakeRemote = {
    watch: (f: (state: string) => void) => {
      watchers.add(f);
      f("connected");
      return () => {
        watchers.delete(f);
      };
    },
    watchPending: () => () => {},
    mirror: (
      collection: string,
      onChange?: (changes: { upserted: (typeof sessionRow)[]; removed: string[] }) => void,
    ) => {
      if (collection === "sessions") onSessionsChange = onChange;
      return {
        get synced() {
          return collection === "sessions" ? sessionsSynced : true;
        },
        get size() {
          return collection === "sessions" ? currentRows.length : 0;
        },
        get: (id: string) =>
          collection === "sessions" ? currentRows.find((r) => r.id === id) : undefined,
        close() {},
        rows: () => (collection === "sessions" ? currentRows : []),
      };
    },
    query: (name: string) =>
      name === "api.catalogue"
        ? Promise.resolve(catalogue02104())
        : Promise.resolve(new Uint8Array()),
    command: async (name: string): Promise<CommandOutcome> => {
      sent.push(name);
      return nextArchiveOutcome;
    },
    openChannel: async () => {},
    close() {},
  } as unknown as Remote;
  const peerKey = new Uint8Array(32).fill(15);
  const fakeDevice = {
    node: peerKey,
    network: new Uint8Array(32).fill(16),
    url: undefined,
    keypair: { publicKey: new Uint8Array(32).fill(17) },
    roster: {
      owners: () => [
        {
          noiseKey: peerKey,
          nodeId: new Uint8Array(32).fill(18),
          name: "Synthetic 0.2.104",
          meta: new TextEncoder().encode("linux"),
          relays: [],
          conflict: false,
        },
      ],
      admitted: () => ({ name: "Synthetic 0.2.104" }),
      networkName: () => "Synthetic",
    },
    watchRoster: () => () => {},
    client: () => ({
      watch: () => () => {},
      connect: async () => {},
      close: () => {},
    }),
  };
  const client = new NativeClient(memoryDeviceStore());
  try {
    Object.assign(KeptDevice, { open: async () => fakeDevice });
    Object.assign(State, {
      open: async () => ({
        extension: () => ({}),
        node: () => fakeRemote,
        close: async () => {},
      }),
    });
    await client.restore();
    for (const watcher of [...watchers]) watcher("connected");

    // 1. Before sessions mirror finishes syncing (parent arrived, child has not),
    //    archiveSession refuses and sends nothing.
    sessionsSynced = false;
    currentRows = [sessionRow];
    onSessionsChange?.({ upserted: [sessionRow], removed: [] });
    for (let i = 0; i < 20 && client.snapshot.sessions.length === 0; i++) await ticks(15);
    expect(client.snapshot.sessions).toHaveLength(1);
    expect(client.snapshot.sessionsReady).toBe(false);
    await expect(client.archiveSession(sessionId)).rejects.toThrow("still syncing");
    expect(sent).toEqual([]);

    // 2. Child arrives in the final sync batch: archiveSession refuses with
    //    child-conversation error and sends nothing.
    sessionsSynced = true;
    currentRows = [sessionRow, childRow];
    onSessionsChange?.({ upserted: [childRow], removed: [] });
    for (let i = 0; i < 20 && !client.snapshot.sessionsReady; i++) await ticks(15);
    expect(client.snapshot.sessionsReady).toBe(true);
    await expect(client.archiveSession(sessionId)).rejects.toThrow("child conversations");
    expect(sent).toEqual([]);

    // 3. Once no children remain and sessionsReady is true, a 0.2.104 Empty
    //    response (different from 0.2.105 ArchiveResult) succeeds cleanly.
    currentRows = [sessionRow];
    onSessionsChange?.({ upserted: [], removed: [childId] });
    for (let i = 0; i < 20 && client.snapshot.sessions.length !== 1; i++) await ticks(15);
    nextArchiveOutcome = { accepted: true, result: new Uint8Array() };
    await client.archiveSession(sessionId);
    expect(sent).toEqual(["session.archive"]);

    // 4. A 0.2.104 rejection is surfaced as failure, never misreported as success.
    nextArchiveOutcome = {
      accepted: false,
      code: "failed_precondition",
      message: "cannot archive running child",
    };
    await expect(client.archiveSession(sessionId)).rejects.toThrow("cannot archive running child");

    // 5. unknown_command from an older Node surfaces MISMATCH rather than success.
    nextArchiveOutcome = {
      accepted: false,
      code: "unknown_command",
      message: "no command named session.archive",
    };
    await expect(client.archiveSession(sessionId)).rejects.toThrow(MISMATCH);
  } finally {
    try {
      await client.close();
    } finally {
      Object.assign(State, { open: openState });
      Object.assign(KeptDevice, { open: openKept });
    }
  }
});

test("local account sign-in requires the matching provider channel", async () => {
  const current = node("same");
  guardWrites(current.remote);
  current.go("connected");
  await current.remote.openChannel("provider.signIn", new Uint8Array(), {});
  expect(current.sent).toEqual(["provider.signIn"]);
  const old = node(catalogue((set) => renamed(set, "provider.signIn", "provider.other")));
  guardWrites(old.remote);
  old.go("connected");
  await expect(old.remote.openChannel("provider.signIn", new Uint8Array(), {})).rejects.toThrow(
    MISMATCH,
  );
  expect(old.sent).toEqual([]);
});
