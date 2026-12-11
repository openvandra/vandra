import {
  type CloudflareAccount,
  type CloudflareConnect,
  CloudflareProblem,
  CloudflareStage,
  CloudflareState,
  type CloudflareZone,
  RelaySourceKind,
  type Relays,
} from "@vandra/app";
import type { MessageKey } from "../shared/messages.ts";
import { MAX_RELAYS } from "./relays.ts";

// RelayOrigin is where a relay of the list comes from: added by hand, or
// the Network's Worker. The Worker is managed here when this Node holds the
// token for it, which the Network's Nodes share: it can then delete it too.
export type RelayOrigin = { kind: "manual" } | { kind: "cloudflare"; managed: boolean };

export function relayOrigin(relays: Relays, index: number): RelayOrigin {
  const source = relays.sources[index];
  if (source?.kind !== RelaySourceKind.CLOUDFLARE || !source.cloudflare) return { kind: "manual" };
  const cf = relays.cloudflare;
  const managed =
    !!cf?.connected &&
    cf.account === source.cloudflare.account &&
    cf.script === source.cloudflare.script;
  return { kind: "cloudflare", managed };
}

// CloudflareOffer is what the page offers for the Network's Worker: connect
// one, disconnect a token this Node holds whose Worker is not on the list
// (deployed while the list was full), and show a deploy not on the list
// yet: one under way, or one that failed before its Worker was listed.
export type CloudflareOffer = { connect: boolean; unlisted: boolean; pending: boolean };

export function cloudflareOffer(relays: Relays | undefined): CloudflareOffer {
  const cf = relays?.cloudflare;
  if (!relays || !cf || relays.fixed) return { connect: false, unlisted: false, pending: false };
  const listed = relays.urls.some((_, i) => {
    const origin = relayOrigin(relays, i);
    return origin.kind === "cloudflare" && origin.managed;
  });
  if (cf.state === CloudflareState.DEPLOYING)
    return { connect: false, unlisted: false, pending: !listed };
  const room = relays.urls.length < MAX_RELAYS || listed;
  return {
    connect: cf.available && room && (!cf.connected || cf.state === CloudflareState.FAILED),
    unlisted: cf.connected && !listed,
    pending: !listed && !cf.connected && cf.state === CloudflareState.FAILED,
  };
}

export function problemKey(
  problem: CloudflareProblem,
  stage = CloudflareStage.UNSPECIFIED,
): MessageKey {
  switch (problem) {
    case CloudflareProblem.TOKEN:
      return "cloudflare.problem.token";
    case CloudflareProblem.PERMISSION:
      return "cloudflare.problem.permission";
    case CloudflareProblem.NO_ACCOUNT:
      return "cloudflare.problem.noAccount";
    case CloudflareProblem.UNHEALTHY:
      return "cloudflare.problem.unhealthy";
    case CloudflareProblem.HEALTH_RESPONSE:
      return "cloudflare.problem.healthResponse";
    case CloudflareProblem.HEALTH_DEPLOYMENT:
      return "cloudflare.problem.healthDeployment";
    case CloudflareProblem.LIST_FULL:
      return "cloudflare.problem.listFull";
    case CloudflareProblem.NEWER:
      return "cloudflare.problem.newer";
    case CloudflareProblem.HOST:
      return "cloudflare.problem.host";
    case CloudflareProblem.UNREACHED:
      return "cloudflare.problem.unreached";
    default:
      switch (stage) {
        case CloudflareStage.CHECKING:
          return "cloudflare.problem.checking";
        case CloudflareStage.UPLOADING:
          return "cloudflare.problem.uploading";
        case CloudflareStage.ROUTING:
          return "cloudflare.problem.routing";
        default:
          return "cloudflare.problem.failed";
      }
  }
}

// workersDevBlocked tells whether url is a relay on workers.dev that this
// Node cannot reach because its network misdirects workers.dev.
export function workersDevBlocked(relays: Relays, url: string): boolean {
  if (!relays.workersDevMisdirected) return false;
  const state = relays.states.find((s) => s.url === url);
  return !state?.connected && URL.canParse(url) && new URL(url).hostname.endsWith(".workers.dev");
}

// DeployStep is a stage of a deploy, as the dialog lists them: done, under
// way or still to come.
export type DeployStep = { key: MessageKey; at: "done" | "now" | "next" };

const STAGES: [CloudflareStage, MessageKey][] = [
  [CloudflareStage.CHECKING, "cloudflare.stage.checking"],
  [CloudflareStage.UPLOADING, "cloudflare.stage.uploading"],
  [CloudflareStage.ROUTING, "cloudflare.stage.routing"],
  [CloudflareStage.ANSWERING, "cloudflare.stage.answering"],
];

// deploySteps lists a deploy's stages as far as stage, the one under way.
export function deploySteps(stage: CloudflareStage): DeployStep[] {
  const now = Math.max(
    0,
    STAGES.findIndex(([s]) => s === stage),
  );
  return STAGES.map(([, key], i) => ({ key, at: i < now ? "done" : i === now ? "now" : "next" }));
}

// CloudflarePlace is where the Worker answers: on workers.dev alone, with
// an empty host, or at a host in one of the account's zones too.
export type CloudflarePlace = { zone: string; host: string };

export const WORKERS_DEV: CloudflarePlace = { zone: "", host: "" };

const HOST_LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

// placeIn is the host named name in zone, as "relay" in example.com; none
// if name is not one label of a host name.
export function placeIn(
  name: string,
  zone: Pick<CloudflareZone, "id" | "name">,
): CloudflarePlace | undefined {
  const label = name.trim().toLowerCase();
  const host = `${label}.${zone.name}`;
  return HOST_LABEL.test(label) && host.length <= 253 ? { zone: zone.id, host } : undefined;
}

// ConnectStep is where the connect dialog is: asking for a token, for one
// of the token's accounts, for where the Worker answers, or following the
// deploy the Node started.
export type ConnectStep =
  | { kind: "token" }
  | { kind: "account"; accounts: CloudflareAccount[] }
  | { kind: "place"; account: string; zones: CloudflareZone[]; zonesDenied: boolean }
  | { kind: "deploying" }
  | { kind: "done"; note?: MessageKey }
  | { kind: "failed"; problem: MessageKey };

// connectStep follows the Node's answer to the last connect, if any, and
// the state the Node reports since.
export function connectStep(
  answer: CloudflareConnect | undefined,
  relays: Relays | undefined,
): ConnectStep {
  if (!answer) return { kind: "token" };
  if (answer.accounts.length > 1) return { kind: "account", accounts: answer.accounts };
  if (answer.place)
    return {
      kind: "place",
      account: answer.account,
      zones: answer.zones,
      zonesDenied: answer.zonesDenied,
    };
  const cf = relays?.cloudflare;
  switch (cf?.state) {
    case CloudflareState.DONE:
      return cf.problem ? { kind: "done", note: problemKey(cf.problem) } : { kind: "done" };
    case CloudflareState.FAILED:
      return { kind: "failed", problem: problemKey(cf.problem, cf.stage) };
    default:
      return { kind: "deploying" };
  }
}
