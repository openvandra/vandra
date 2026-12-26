import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { PastSessionSchema, ProjectSchema, SessionSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { Latency } from "../node/latency.ts";
import type { NodeClient } from "../node/nodes.ts";
import { emptyNodeModel } from "./nodeModels.ts";
import { projectsList } from "./projectsList.ts";
import { searchFound } from "./SearchDialog.tsx";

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
const [first, second] = nodes.map((n) => n.entry.key) as [string, string];

it("finds every machine's projects, those only in history too, and conversations by title, by machine, and a folder to add", () => {
  const models = new Map(nodes.map(({ entry, client }) => [entry.key, emptyNodeModel(client)]));
  models.get(first)!.projects = [create(ProjectSchema, { path: "/work/orchard", addedMs: 1n })];
  models.get(first)!.history = [
    create(PastSessionSchema, { id: "p", cwd: "/work/garden", updatedMs: 2n }),
  ];
  models.get(second)!.projects = [create(ProjectSchema, { path: "/work/pears" })];
  const rows = projectsList(nodes, models, new Map(), new Uint8Array(32));
  const sessions = [
    { id: `${first}:a`, row: create(SessionSchema, { id: "a", title: "Prune the orchard" }) },
    {
      id: `${first}:b`,
      row: create(SessionSchema, { id: "b", title: "Old work", unlisted: true }),
    },
    { id: `${second}:c`, row: create(SessionSchema, { id: "c", title: "Prune the pears" }) },
  ];
  const names = (text: string) => {
    const f = searchFound(rows, sessions, text, first, [first, second]);
    return [
      f.machines.map((m) => [
        m.node,
        m.projects.map((r) => [r.path, r.listed]),
        m.conversations.map((c) => c.id),
      ]),
      f.path,
    ];
  };
  // Before the reader types, the latest of each here.
  expect(names("")).toEqual([
    [
      [
        first,
        [
          ["/work/garden", false],
          ["/work/orchard", true],
        ],
        [`${first}:a`],
      ],
    ],
    "",
  ]);
  expect(names("gard")).toEqual([[[first, [["/work/garden", false]], []]], ""]);
  // Typed, every machine's, by machine, this one first.
  expect(names("prune")).toEqual([
    [
      [first, [], [`${first}:a`]],
      [second, [], [`${second}:c`]],
    ],
    "",
  ]);
  expect(names("pears")).toEqual([[[second, [["/work/pears", true]], [`${second}:c`]]], ""]);
  expect(names("/work/new")).toEqual([[], "/work/new"]);
  expect(names("/work/orchard")).toEqual([[[first, [["/work/orchard", true]], []]], ""]);
});
