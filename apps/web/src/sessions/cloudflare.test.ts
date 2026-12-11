import { create } from "@bufbuild/protobuf";
import {
  CloudflareConnectSchema,
  CloudflareProblem,
  CloudflareStage,
  CloudflareState,
  RelaySourceKind,
  RelaysSchema,
} from "@vandra/app";
import { expect, it } from "vitest";
import {
  cloudflareOffer,
  connectStep,
  deploySteps,
  placeIn,
  relayOrigin,
  workersDevBlocked,
} from "./cloudflare.ts";
import { MAX_RELAYS } from "./relays.ts";

const here = "0".repeat(32);
const there = "1".repeat(32);
const manual = { kind: RelaySourceKind.MANUAL };
const worker = (account: string) => ({
  kind: RelaySourceKind.CLOUDFLARE,
  cloudflare: { account, script: "vandra-relay" },
});

function relays(
  sources: (typeof manual | ReturnType<typeof worker>)[],
  cloudflare: { connected?: boolean; state?: CloudflareState; available?: boolean } = {},
) {
  return create(RelaysSchema, {
    urls: sources.map((_, i) => `wss://${i}.example/`),
    sources,
    cloudflare: {
      available: true,
      state: CloudflareState.IDLE,
      account: here,
      script: "vandra-relay",
      ...cloudflare,
    },
  });
}

it("manages the Worker of the token this Node holds", () => {
  const list = relays([manual, worker(here), worker(there)], { connected: true });
  expect(relayOrigin(list, 0)).toEqual({ kind: "manual" });
  expect(relayOrigin(list, 1)).toEqual({ kind: "cloudflare", managed: true });
  expect(relayOrigin(list, 2)).toEqual({ kind: "cloudflare", managed: false });
  // Before the token reaches this Node, the Worker is a relay like another.
  expect(relayOrigin(relays([worker(here)]), 0)).toEqual({ kind: "cloudflare", managed: false });
});

it("offers to connect only with room on the list and no working Worker held", () => {
  expect(cloudflareOffer(relays([]))).toEqual({ connect: true, unlisted: false, pending: false });
  expect(cloudflareOffer(relays(Array(5).fill(manual))).connect).toBe(true);
  expect(cloudflareOffer(relays(Array(MAX_RELAYS).fill(manual))).connect).toBe(false);
  expect(cloudflareOffer(relays([], { available: false })).connect).toBe(false);
  expect(
    cloudflareOffer(relays([worker(here)], { connected: true, state: CloudflareState.DONE })),
  ).toEqual({
    connect: false,
    unlisted: false,
    pending: false,
  });
  // A revoked token can be replaced, even with the list full of its Worker and others.
  expect(
    cloudflareOffer(
      relays([...Array(MAX_RELAYS - 1).fill(manual), worker(here)], {
        connected: true,
        state: CloudflareState.FAILED,
      }),
    ).connect,
  ).toBe(true);
  // A Worker removed from the list on another Node can still be disconnected here.
  expect(cloudflareOffer(relays([manual], { connected: true })).unlisted).toBe(true);
  expect(
    cloudflareOffer(relays([], { connected: true, state: CloudflareState.DEPLOYING })),
  ).toEqual({
    connect: false,
    unlisted: false,
    pending: true,
  });
});

it("shows a first deploy while it runs and after it fails, before any token is kept", () => {
  // The first deploy keeps no token until it succeeds: the page still shows it.
  expect(cloudflareOffer(relays([manual], { state: CloudflareState.DEPLOYING })).pending).toBe(
    true,
  );
  const failed = cloudflareOffer(relays([manual], { state: CloudflareState.FAILED }));
  expect(failed).toEqual({ connect: true, unlisted: false, pending: true });
  // A deploy of a Worker already listed shows on its row instead.
  expect(
    cloudflareOffer(relays([worker(here)], { connected: true, state: CloudflareState.DEPLOYING }))
      .pending,
  ).toBe(false);
});

it("asks for an account before following the deploy", () => {
  const accounts = [
    { id: "a".repeat(32), name: "One" },
    { id: "b".repeat(32), name: "Two" },
  ];
  expect(connectStep(undefined, relays([])).kind).toBe("token");
  expect(connectStep(create(CloudflareConnectSchema, { accounts }), relays([])).kind).toBe(
    "account",
  );
  const started = create(CloudflareConnectSchema);
  expect(connectStep(started, relays([], { state: CloudflareState.DEPLOYING })).kind).toBe(
    "deploying",
  );
  const failed = relays([], { state: CloudflareState.FAILED });
  failed.cloudflare!.problem = CloudflareProblem.PERMISSION;
  expect(connectStep(started, failed)).toEqual({
    kind: "failed",
    problem: "cloudflare.problem.permission",
  });
  failed.cloudflare!.stage = CloudflareStage.ROUTING;
  failed.cloudflare!.problem = CloudflareProblem.FAILED;
  expect(connectStep(started, failed)).toEqual({
    kind: "failed",
    problem: "cloudflare.problem.routing",
  });
});

it("asks where the Worker answers before deploying, at a host of one label", () => {
  const zones = [{ id: "c".repeat(32), name: "example.com" }];
  const asked = create(CloudflareConnectSchema, { place: true, account: here, zones });
  expect(connectStep(asked, relays([]))).toMatchObject({ kind: "place", account: here });
  expect(placeIn(" Relay ", zones[0]!)).toEqual({
    zone: "c".repeat(32),
    host: "relay.example.com",
  });
  for (const name of ["", "a.b", "-relay", "relay-", "re lay", "x".repeat(64)]) {
    expect(placeIn(name, zones[0]!)).toBeUndefined();
  }
});

it("blames a misdirected workers.dev only for a relay there that is down", () => {
  const list = create(RelaysSchema, {
    urls: ["wss://r.x.workers.dev/", "wss://up.x.workers.dev/", "wss://relay.example.com/"],
    states: [{ url: "wss://up.x.workers.dev/", connected: true }],
    workersDevMisdirected: true,
  });
  expect(list.urls.map((url) => workersDevBlocked(list, url))).toEqual([true, false, false]);
  list.workersDevMisdirected = false;
  expect(workersDevBlocked(list, "wss://r.x.workers.dev/")).toBe(false);
});

it("lists a deploy's stages up to the one under way", () => {
  expect(deploySteps(CloudflareStage.ROUTING).map((s) => s.at)).toEqual([
    "done",
    "done",
    "now",
    "next",
  ]);
  // Before the Node says, the first is under way.
  expect(deploySteps(CloudflareStage.UNSPECIFIED)[0]?.at).toBe("now");
});

it("finishes a deploy this machine does not reach with a note, not a failure", () => {
  const done = relays([worker(here)], { connected: true, state: CloudflareState.DONE });
  done.cloudflare!.problem = CloudflareProblem.UNREACHED;
  expect(connectStep(create(CloudflareConnectSchema), done)).toEqual({
    kind: "done",
    note: "cloudflare.problem.unreached",
  });
});
