import { fromBinary } from "@bufbuild/protobuf";
import type { Remote, RowChanges } from "@openvandra/keywire/state";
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
import { mirroredRows } from "./mirroredRows.ts";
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
function collectionsOf(model: NodeModel): [string, (changes: RowChanges) => void][] {
  return [
    [ANTIGRAVITY, mirroredRows(decodeAntigravity, ([row]) => (model.antigravity = row))],
    [CHILD_DEFAULTS, mirroredRows(decodeChildDefaults, ([row]) => (model.childDefaults = row))],
    [
      PROJECT_CHILD_DEFAULTS,
      mirroredRows(
        (data, id) => [id, decodeChildDefaults(data)] as const,
        (rows) => (model.projectDefaults = new Map(rows)),
      ),
    ],
    [
      PROJECTS,
      mirroredRows(
        (data) => fromBinary(ProjectSchema, data),
        (rows) => (model.projects = rows),
      ),
    ],
    [SESSIONS, mirroredRows(decodeSession, (rows) => (model.sessions = rows))],
    [
      EXIT_PARTICIPATION,
      mirroredRows(decodeExitParticipation, ([row]) => (model.exitParticipation = row)),
    ],
    [EXITS, mirroredRows(decodeExit, (rows) => (model.exits = rows))],
    [EXIT_GRANTS, mirroredRows(decodeExitGrant, (rows) => (model.exitGrants = rows))],
    [
      EXIT_ENGINES,
      mirroredRows(decodeExitEngines, (rows) => {
        model.exitEngines = new Map(rows.map((row) => [row.exitId, row]));
      }),
    ],
    [SHARES, mirroredRows(decodeShare, (rows) => (model.shares = rows))],
    [REVIEWS, mirroredRows(decodeReview, (rows) => (model.reviews = rows))],
    [AUDIT, mirroredRows(decodeAuditEvent, (rows) => (model.audit = rows))],
    [REQUESTS, mirroredRows(decodeRequest, (rows) => (model.requests = rows))],
    [PROMPTS, mirroredRows(decodePrompt, (rows) => (model.prompts = rows))],
    [HISTORY, mirroredRows(decodePastSession, (rows) => (model.history = rows))],
    [AGENTS, mirroredRows(decodeAgent, (rows) => (model.agents = rows))],
    [MISSING_AGENTS, mirroredRows(decodeMissingAgent, (rows) => (model.missing = rows))],
    [PROVIDERS, mirroredRows(decodeProvider, (rows) => (model.providers = rows))],
    [
      LIMITS,
      mirroredRows(decodeProviderLimits, (rows) => {
        model.limits = new Map(rows.map((row) => [row.provider, row]));
      }),
    ],
    [PAIRINGS, mirroredRows(decodePairing, (rows) => (model.pairings = rows))],
    [USAGE_HOURS, mirroredRows(decodeHourUsage, (rows) => (model.hours = rows))],
    [
      USAGE,
      mirroredRows(decodeSessionUsage, (rows) => {
        model.usage = new Map(rows.map((row) => [usageId(row.agent, row.native), row]));
      }),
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
            (changes) => {
              update(changes);
              Object.assign(model, nodeSync(h.mirrors));
              keepSoon(entry.key, h, mirror);
              publish();
            },
            copies.get(collection),
          );
          h.mirrors.push(mirror);
          if (mirror.size) update({ upserted: [...mirror.rows()], removed: [] });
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
