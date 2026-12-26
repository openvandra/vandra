import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import {
  type HourUsage,
  HourUsageSchema,
  PastSessionSchema,
  ProjectSchema,
  SessionSchema,
  SessionUsageSchema,
  usageId,
} from "@vandra/app";
import { expect, it } from "vitest";
import { Latency } from "../node/latency.ts";
import type { NodeClient } from "../node/nodes.ts";
import { emptyNodeModel } from "./nodeModels.ts";
import {
  type ProjectRow,
  pastHome,
  projectsList,
  projectUsage,
  visibleProjects,
} from "./projectsList.ts";

const network = new Uint8Array(32);
const nodes: NodeClient[] = [1, 2].map((n) => ({
  entry: {
    key: String(n).repeat(64),
    name: `Node ${n}`,
    endpoints: [],
    state: "connected",
    retries: 0,
    path: "direct",
    via: undefined,
  },
  client: {} as Remote,
  latency: new Latency(),
}));
const session = (cwd: string, createdMs: bigint, extra = {}) =>
  create(SessionSchema, { id: cwd, cwd, createdMs, ...extra });
const past = (cwd: string, updatedMs: bigint, extra = {}) =>
  create(PastSessionSchema, { id: cwd, cwd, updatedMs, ...extra });
const setup = () => new Map(nodes.map(({ entry, client }) => [entry.key, emptyNodeModel(client)]));
const now = new Date(2026, 10, 11, 12).getTime();

it("keeps Nodes separate, groups worktrees and filters names and paths without changing rows", () => {
  const models = setup();
  const first = models.get(nodes[0]!.entry.key)!;
  first.sessions = [
    session("/work/one/orchard", 1n),
    session("/trees/branch", 3n, { checkout: "/work/one/orchard" }),
  ];
  first.projects = [create(ProjectSchema, { path: "/work/garden", addedMs: 5n })];
  first.history = [past("/trees/other", 9n, { checkout: "/work/one/orchard" })];
  models.get(nodes[1]!.entry.key)!.sessions = [
    session("/work/two/orchard", 2n),
    session("/work/garden", 6n),
  ];
  const rows = projectsList(nodes, models, new Map(), network);
  expect(rows).toHaveLength(4);
  const orchards = visibleProjects(rows, "ORCHARD", "", "recent");
  expect(orchards.map((p) => [p.path, p.hint, p.conversations.length])).toEqual([
    ["/work/one/orchard", "one", 2],
    ["/work/two/orchard", "two", 1],
  ]);
  expect(visibleProjects(rows, "/WORK/GARDEN", "", "recent").map((p) => p.node.key)).toEqual([
    nodes[1]!.entry.key,
    nodes[0]!.entry.key,
  ]);
  expect(visibleProjects(rows, "", nodes[0]!.entry.key, "name").map((p) => p.name)).toEqual([
    "garden",
    "orchard",
  ]);
  expect(rows).toHaveLength(4);
});

it("uses native usage activity for recent sorting and leaves unlisted conversations out", () => {
  const models = setup();
  const model = models.get(nodes[0]!.entry.key)!;
  model.sessions = [
    session("/work/older", 1n, { agent: "test-agent", native: "thread" }),
    session("/work/newer", 5n),
    session("/work/closed", 20n, { unlisted: true }),
  ];
  model.usage.set(
    usageId("test-agent", "thread"),
    create(SessionUsageSchema, { agent: "test-agent", native: "thread", updatedMs: 10n }),
  );
  const rows = visibleProjects(projectsList(nodes, models, new Map(), network), "", "", "recent");
  expect(rows.map((p) => [p.path, p.active])).toEqual([
    ["/work/older", 10],
    ["/work/newer", 5],
  ]);
});

it("counts history and projects off the sidebar, ignoring a removal's time", () => {
  const models = setup();
  const model = models.get(nodes[0]!.entry.key)!;
  model.projects = [
    create(ProjectSchema, { path: "/work/hidden", hidden: true, addedMs: 100n }),
    create(ProjectSchema, { path: "/work/live", hidden: true, addedMs: 100n }),
  ];
  model.sessions = [session("/work/live", 1n)];
  model.history = [past("/work/hidden", 20n), past("/work/past", 2n)];
  expect(
    visibleProjects(projectsList(nodes, models, new Map(), network), "", "", "recent").map((p) => [
      p.path,
      p.active,
      p.listed,
    ]),
  ).toEqual([
    ["/work/hidden", 20, false],
    ["/work/past", 2, false],
    ["/work/live", 1, false],
  ]);
});

it("sums all kept hours by the checkout the Node gives, a plain directory as it is", () => {
  const models = setup();
  const model = models.get(nodes[0]!.entry.key)!;
  const checkout = (cwd: string) => (cwd.startsWith("/trees/") ? "/work/repo" : "");
  const hour = (cwd: string, at: number, cost: number, unpriced = 0n) =>
    create(HourUsageSchema, {
      cwd,
      checkout: checkout(cwd),
      hourMs: BigInt(at),
      usage: { cost, requests: 1n, unpriced, tokens: { input: 100n, output: 20n } },
    });
  const from = now - 400 * 86_400_000;
  const hours = [
    hour("/trees/live", now, 2),
    hour("/trees/past", from, 3, 1n),
    hour("/work/repo", from - 1, 20),
    hour("/unknown", now, 7),
  ];
  const sums = projectUsage(hours);
  // However long ago, as far back as the Node keeps hours.
  expect(sums.get("/work/repo")).toMatchObject({ cost: 25, input: 300, output: 60, unpriced: 1 });
  expect(sums.get("/unknown")?.cost).toBe(7);
  expect(sums.has("/trees/live")).toBe(false);
  model.projects = [create(ProjectSchema, { path: "/work/repo" })];
  const remote = models.get(nodes[1]!.entry.key)!;
  remote.projects = [create(ProjectSchema, { path: "/work/repo" })];
  const nodeHours = new Map([
    [nodes[0]!.entry.key, hours],
    [nodes[1]!.entry.key, [hour("/work/repo", now, 11)]],
  ]);
  expect(
    projectsList(nodes, models, nodeHours, network).map((row) => [row.node.key, row.spent?.cost]),
  ).toEqual([
    [nodes[0]!.entry.key, 25],
    [nodes[1]!.entry.key, 11],
  ]);
});

it("ignores gone history when listing projects and sorting their activity", () => {
  const models = setup();
  const model = models.get(nodes[0]!.entry.key)!;
  model.sessions = [session("/work/live", 1n)];
  model.projects = [create(ProjectSchema, { path: "/work/added", addedMs: 2n })];
  model.history = [
    past("/work/past", 3n),
    past("/work/recent", 4n),
    ...["/work/live", "/work/added", "/work/past", "/work/gone"].map((cwd) =>
      past(cwd, 100n, { gone: true }),
    ),
    past("/trees/gone", 200n, { checkout: "/work/repo", gone: true }),
  ];
  expect(
    visibleProjects(projectsList(nodes, models, new Map(), network), "", "", "recent").map((p) => [
      p.path,
      p.active,
    ]),
  ).toEqual([
    ["/work/recent", 4],
    ["/work/past", 3],
    ["/work/added", 2],
    ["/work/live", 1],
  ]);
});

it("sums a usage cwd under its own Node's checkout", () => {
  const models = setup();
  const hours = new Map(
    nodes.map(({ entry }, i): [string, HourUsage[]] => {
      const model = models.get(entry.key)!;
      const checkout = `/work/repo-${i}`;
      model.sessions = [session("/trees/shared", 1n, { checkout })];
      return [
        entry.key,
        [
          create(HourUsageSchema, {
            cwd: "/trees/shared",
            checkout,
            hourMs: BigInt(now),
            usage: { requests: 1n, cost: i + 1 },
          }),
        ],
      ];
    }),
  );
  expect(
    projectsList(nodes, models, hours, network).map((row) => [
      row.node.key,
      row.path,
      row.spent?.cost,
    ]),
  ).toEqual([
    [nodes[0]!.entry.key, "/work/repo-0", 1],
    [nodes[1]!.entry.key, "/work/repo-1", 2],
  ]);
  hours.delete(nodes[0]!.entry.key);
  expect(
    projectsList(nodes, models, hours, network).find((row) => row.node.key === nodes[0]!.entry.key)
      ?.spent,
  ).toBeUndefined();
});

it("finds a project by its name first, and by its path only past the home directory", () => {
  const node = { key: "n" } as ProjectRow["node"];
  const project = (name: string, path: string, active: number) =>
    ({ name, path, active, node }) as ProjectRow;
  const rows = [
    project("orchard", "/Users/gardener/work/orchard", 3),
    project("gardener", "/Users/gardener/notes/gardener", 1),
    project("gardener-tools", "/home/gardener/gardener-tools", 2),
    project("tools", "/Users/gardener/gardener/tools", 4),
  ];
  expect(visibleProjects(rows, "gardener", "", "recent").map((p) => p.name)).toEqual([
    "gardener",
    "gardener-tools",
    "tools",
  ]);
  // A folder is matched from its start: "work" is not "ork"'s.
  expect(visibleProjects(rows, "ork", "", "recent").map((p) => p.name)).toEqual([]);
  expect(pastHome("C:\\Users\\gardener\\work")).toBe("~\\work");
  expect(pastHome("/Users/gardener")).toBe("~");
});
