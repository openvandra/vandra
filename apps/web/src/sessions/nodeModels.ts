import type { Remote } from "@bowl42/keywire/state";
import { fromBinary } from "@bufbuild/protobuf";
import {
  AGENTS,
  ANTIGRAVITY,
  type Antigravity,
  AppCommands,
  AUDIT,
  CHILD_DEFAULTS,
  type ChildDefaults,
  decodeAgent,
  decodeAntigravity,
  decodeAuditEvent,
  decodeChildDefaults,
  decodeHourUsage,
  decodeMissingAgent,
  decodePairing,
  decodePastSession,
  decodePrompt,
  decodeProvider,
  decodeProviderLimits,
  decodeRequest,
  decodeReview,
  decodeSession,
  decodeSessionUsage,
  decodeShare,
  EXIT_ENGINES,
  EXIT_GRANTS,
  EXIT_PARTICIPATION,
  EXITS,
  ExitEnginesSchema,
  ExitGrantSchema,
  ExitParticipationSchema,
  ExitSchema,
  HISTORY,
  type HourUsage,
  LIMITS,
  MISSING_AGENTS,
  PAIRINGS,
  PROJECT_CHILD_DEFAULTS,
  PROJECTS,
  PROMPTS,
  PROVIDERS,
  type Project,
  ProjectSchema,
  REQUESTS,
  REVIEWS,
  SESSIONS,
  SHARES,
  USAGE,
  USAGE_HOURS,
  usageId,
} from "@vandra/app";
import { useEffect, useRef, useState } from "react";
import { wholeBlobs } from "../node/blobs.ts";
import { KeptCommands, type Unsent } from "../node/keptCommands.ts";
import { loadMirrors, saveMirror } from "../node/mirrorCache.ts";
import type { NodeClient } from "../node/nodes.ts";
import { type SharedMirror as Mirror, streamsOf } from "../node/streams.ts";
import { FaviconCache } from "./faviconCache.ts";
import { FileDownloads } from "./fileDownloads.ts";
import { ImageCache } from "./imageCache.ts";
import { nodeSync } from "./nodeSync.ts";

const decodeExitParticipation = (b: Uint8Array) => fromBinary(ExitParticipationSchema, b);
const decodeExit = (b: Uint8Array) => fromBinary(ExitSchema, b);
const decodeExitGrant = (b: Uint8Array) => fromBinary(ExitGrantSchema, b);
const decodeExitEngines = (b: Uint8Array) => fromBinary(ExitEnginesSchema, b);

// emptyNodeModel is a model of a Node yet to be mirrored. Given the Node's
// key, the messages written to it are kept until it takes them.
export function emptyNodeModel(client: Remote, keptBy?: { node: string; sender: string }) {
  const direct = new AppCommands(client);
  const kept =
    keptBy === undefined
      ? undefined
      : new KeptCommands(keptBy.node, keptBy.sender, client, Date.now, (data) =>
          direct.upload(data),
        );
  return {
    client,
    commands: new AppCommands(
      kept
        ? {
            command: (name: string, payload?: Uint8Array) => kept.command(name, payload),
            writeBlob: client.writeBlob.bind(client),
          }
        : client,
    ),
    kept,
    // unsent are the messages written that the Node has yet to take.
    unsent: [] as Unsent[],
    images: new ImageCache(wholeBlobs(client)),
    files: new FileDownloads(client),
    favicons: new FaviconCache(wholeBlobs(client)),
    exitParticipation: undefined as ReturnType<typeof decodeExitParticipation> | undefined,
    exits: [] as ReturnType<typeof decodeExit>[],
    exitGrants: [] as ReturnType<typeof decodeExitGrant>[],
    // exitEngines are what each Exit lends, by its id, as the Network
    // last listed it; an Exit missing is not listed yet.
    exitEngines: new Map<string, ReturnType<typeof decodeExitEngines>>(),
    shares: [] as ReturnType<typeof decodeShare>[],
    reviews: [] as ReturnType<typeof decodeReview>[],
    audit: [] as ReturnType<typeof decodeAuditEvent>[],
    projects: [] as Project[],
    sessions: [] as ReturnType<typeof decodeSession>[],
    // Absence is meaningful only after the view's mirrors have caught up.
    synced: false,
    composerSynced: false,
    requests: [] as ReturnType<typeof decodeRequest>[],
    // prompts are what agents offer without waiting; none for a device
    // paired for a while, which may not read them.
    prompts: [] as ReturnType<typeof decodePrompt>[],
    history: [] as ReturnType<typeof decodePastSession>[],
    agents: [] as ReturnType<typeof decodeAgent>[],
    // missing are the agents the Node looked for and did not find.
    missing: [] as ReturnType<typeof decodeMissingAgent>[],
    providers: [] as ReturnType<typeof decodeProvider>[],
    // childDefaults is what sessions agents start run, as the Node holds
    // the Network's setting; projectDefaults, its projects' overrides.
    antigravity: undefined as Antigravity | undefined,
    childDefaults: undefined as ChildDefaults | undefined,
    projectDefaults: new Map<string, ChildDefaults>(),
    limits: new Map<string, ReturnType<typeof decodeProviderLimits>>(),
    pairings: [] as ReturnType<typeof decodePairing>[],
    usage: new Map<string, ReturnType<typeof decodeSessionUsage>>(),
    // hours are what the Node's agents used, by hour, kept from the start so
    // that a page shows its spend as soon as it opens.
    hours: [] as HourUsage[],
  };
}
export type NodeModel = ReturnType<typeof emptyNodeModel>;

// networkAntigravity is the newest Antigravity mode the Nodes hold.
export const networkAntigravity = (models: Iterable<NodeModel>) =>
  [...models]
    .map((m) => m.antigravity)
    .filter((v) => v !== undefined)
    .sort((a, b) => Number(b.changedMs - a.changedMs))[0];

// collectionsOf are what a model mirrors of its Node, and how each sets
// the model from its rows.
function collectionsOf(model: NodeModel): [string, (rows: Uint8Array[], ids: string[]) => void][] {
  return [
    [ANTIGRAVITY, (rows) => (model.antigravity = rows[0] && decodeAntigravity(rows[0]))],
    [CHILD_DEFAULTS, (rows) => (model.childDefaults = rows[0] && decodeChildDefaults(rows[0]))],
    [
      PROJECT_CHILD_DEFAULTS,
      (rows, ids) =>
        (model.projectDefaults = new Map(
          rows.map((data, i) => [ids[i]!, decodeChildDefaults(data)]),
        )),
    ],
    [PROJECTS, (rows) => (model.projects = rows.map((data) => fromBinary(ProjectSchema, data)))],
    [SESSIONS, (rows) => (model.sessions = rows.map(decodeSession))],
    [
      EXIT_PARTICIPATION,
      (rows) => (model.exitParticipation = rows[0] && decodeExitParticipation(rows[0])),
    ],
    [EXITS, (rows) => (model.exits = rows.map(decodeExit))],
    [EXIT_GRANTS, (rows) => (model.exitGrants = rows.map(decodeExitGrant))],
    [
      EXIT_ENGINES,
      (rows) =>
        (model.exitEngines = new Map(
          rows.map((data) => {
            const row = decodeExitEngines(data);
            return [row.exitId, row];
          }),
        )),
    ],
    [SHARES, (rows) => (model.shares = rows.map(decodeShare))],
    [REVIEWS, (rows) => (model.reviews = rows.map(decodeReview))],
    [AUDIT, (rows) => (model.audit = rows.map(decodeAuditEvent))],
    [REQUESTS, (rows) => (model.requests = rows.map(decodeRequest))],
    [PROMPTS, (rows) => (model.prompts = rows.map(decodePrompt))],
    [HISTORY, (rows) => (model.history = rows.map(decodePastSession))],
    [AGENTS, (rows) => (model.agents = rows.map(decodeAgent))],
    [MISSING_AGENTS, (rows) => (model.missing = rows.map(decodeMissingAgent))],
    [PROVIDERS, (rows) => (model.providers = rows.map(decodeProvider))],
    [
      LIMITS,
      (rows) =>
        (model.limits = new Map(
          rows.map((data) => {
            const row = decodeProviderLimits(data);
            return [row.provider, row];
          }),
        )),
    ],
    [PAIRINGS, (rows) => (model.pairings = rows.map(decodePairing))],
    [USAGE_HOURS, (rows) => (model.hours = rows.map(decodeHourUsage))],
    [
      USAGE,
      (rows) =>
        (model.usage = new Map(
          rows.map((data) => {
            const row = decodeSessionUsage(data);
            return [usageId(row.agent, row.native), row];
          }),
        )),
    ],
  ];
}

// unkept are the collections never kept on the device: a link an agent
// offers may carry a sign-in, and lives only as long as the Node shows it.
const unkept = new Set([PROMPTS]);

// keepAfterMs is how long a mirror stays unchanged before it is kept, so
// that a burst of changes is kept once.
const keepAfterMs = 3000;

interface Held {
  model: NodeModel;
  mirrors: Mirror[];
  // keeping are the mirrors changed since last kept, each with its timer.
  keeping: Map<Mirror, ReturnType<typeof setTimeout>>;
}

// Reconcile by client so path and roster changes never reset live mirrors.
// Each Node's mirrors start from what was kept of them, so a Node out of
// reach still shows as it last was.
export function useNodeModels(nodes: NodeClient[], sender: string): Map<string, NodeModel> {
  const held = useRef(new Map<string, Held>());
  const [models, setModels] = useState(new Map<string, NodeModel>());
  useEffect(() => {
    const publish = () =>
      setModels(new Map([...held.current].map(([key, { model }]) => [key, { ...model }])));
    const clients = new Map(nodes.map(({ entry, client }) => [entry.key, client]));
    for (const [key, value] of held.current) {
      if (clients.get(key) === value.model.client && value.model.kept?.sender === sender) continue;
      release(key, value);
      held.current.delete(key);
    }
    for (const { entry, client } of nodes) {
      if (held.current.has(entry.key)) continue;
      const model = emptyNodeModel(client, { node: entry.key, sender });
      const h: Held = { model, mirrors: [], keeping: new Map() };
      void model.kept?.start(() => {
        model.unsent = model.kept?.unsent() ?? [];
        publish();
      });
      held.current.set(entry.key, h);
      const collections = collectionsOf(model);
      void loadMirrors(
        entry.key,
        collections.map(([c]) => c).filter((c) => !unkept.has(c)),
      ).then((copies) => {
        if (held.current.get(entry.key) !== h) return;
        for (const [collection, update] of collections) {
          const mirror: Mirror = streamsOf(client).mirror(
            collection,
            () => {
              const rows = [...mirror.rows()];
              update(
                rows.map((r) => r.data),
                rows.map((r) => r.id),
              );
              Object.assign(model, nodeSync(h.mirrors));
              keepSoon(entry.key, h, mirror);
              publish();
            },
            copies.get(collection),
          );
          h.mirrors.push(mirror);
          if (copies.has(collection)) {
            const rows = [...mirror.rows()];
            update(
              rows.map((r) => r.data),
              rows.map((r) => r.id),
            );
          }
        }
        Object.assign(model, nodeSync(h.mirrors));
        publish();
      });
    }
    publish();
  }, [nodes, sender]);
  useEffect(() => {
    const flush = () => {
      for (const [key, h] of held.current) keepNow(key, h);
    };
    addEventListener("pagehide", flush);
    return () => {
      removeEventListener("pagehide", flush);
      for (const [key, h] of held.current) release(key, h);
      held.current.clear();
    };
  }, []);
  return models;
}

function keepSoon(node: string, h: Held, mirror: Mirror) {
  if (h.keeping.has(mirror)) return;
  h.keeping.set(
    mirror,
    setTimeout(() => {
      h.keeping.delete(mirror);
      keep(node, mirror);
    }, keepAfterMs),
  );
}

function keepNow(node: string, h: Held) {
  for (const [mirror, timer] of h.keeping) {
    clearTimeout(timer);
    keep(node, mirror);
  }
  h.keeping.clear();
}

function keep(node: string, mirror: Mirror) {
  if (unkept.has(mirror.collection)) return;
  const copy = mirror.copy();
  if (copy) void saveMirror(node, mirror.collection, copy);
}

function release(node: string, h: Held) {
  keepNow(node, h);
  h.model.kept?.close();
  for (const mirror of h.mirrors) mirror.close();
}
