import { create, toBinary } from "@bufbuild/protobuf";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import {
  type AppCommands,
  DirectoriesSchema,
  PastSessionSchema,
  ProjectSchema,
  scopedId,
} from "@vandra/app";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, expect, it, vi } from "vitest";
import { emptyNodeModel, type NodeModel } from "./nodeModels.ts";
import { useProjectActions } from "./useProjectActions.tsx";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

const entry = "01".repeat(32);
const remote = "02".repeat(32);
const path = "/work/orchard";
const setup = (selected = entry) => {
  const location = { hash: "#/" };
  vi.stubGlobal("location", location);
  vi.stubGlobal("localStorage", { setItem: vi.fn() });
  const models = new Map(
    [entry, remote].map((node) => [
      node,
      {
        ...emptyNodeModel({
          query: vi
            .fn()
            .mockResolvedValue(toBinary(DirectoriesSchema, create(DirectoriesSchema, { path }))),
        } as unknown as Remote),
        projects: [create(ProjectSchema, { path })],
        commands: {
          addProject: vi.fn().mockResolvedValue({ accepted: true }),
          removeProject: vi.fn().mockResolvedValue({ accepted: true }),
        } as unknown as AppCommands,
      },
    ]),
  );
  return { models, location, actions: actionsFor(models, selected) };
};

function ActionsHarness({
  models,
  selected,
  capture,
}: {
  models: Map<string, NodeModel>;
  selected: string;
  capture: (actions: ReturnType<typeof useProjectActions>) => void;
}) {
  capture(useProjectActions(models, selected, entry));
  return null;
}

function actionsFor(models: Map<string, NodeModel>, selected: string) {
  let actions: ReturnType<typeof useProjectActions>;
  renderToStaticMarkup(
    <ActionsHarness
      models={models}
      selected={selected}
      capture={(value) => {
        actions = value;
      }}
    />,
  );
  return actions!;
}

it("adds on the selected Node and opens its page only after acceptance", async () => {
  const { models, location, actions } = setup(remote);
  let accept!: (value: CommandOutcome) => void;
  vi.mocked(models.get(remote)!.commands.addProject).mockReturnValue(
    new Promise((resolve) => {
      accept = resolve;
    }),
  );
  const adding = actions.addAndOpen(path);
  expect(location.hash).toBe("#/");
  accept({ accepted: true });
  await adding;
  expect(models.get(remote)!.commands.addProject).toHaveBeenCalledWith(path);
  expect(models.get(entry)!.commands.addProject).not.toHaveBeenCalled();
  expect(location.hash).toBe(`#/n/${remote.slice(0, 12)}/p/%2Fwork%2Forchard`);
});

it("opens a new conversation instead when the project was added for one", async () => {
  const { models, location, actions } = setup();
  vi.mocked(models.get(entry)!.commands.addProject).mockResolvedValue({ accepted: true });
  await actions.addAndOpen(path, entry, "new");
  expect(location.hash).toBe("#/new/%2Fwork%2Forchard");
});

it("keeps the current page when adding is rejected", async () => {
  const { models, location, actions } = setup();
  vi.mocked(models.get(entry)!.commands.addProject).mockResolvedValue({
    accepted: false,
    code: "invalid",
    message: "Directory missing",
  });
  expect(await actions.addAndOpen(path)).toMatchObject({ accepted: false, code: "invalid" });
  expect(location.hash).toBe("#/");
});

it("opens the canonical project the Node resolves from a symlink path", async () => {
  const { models, location, actions } = setup();
  const canonical = "/work/real-orchard";
  vi.mocked(models.get(entry)!.client.query).mockResolvedValue(
    toBinary(DirectoriesSchema, create(DirectoriesSchema, { path: canonical })),
  );
  await actions.addAndOpen(path);
  expect(models.get(entry)!.commands.addProject).toHaveBeenCalledWith(path);
  expect(location.hash).toBe("#/p/%2Fwork%2Freal-orchard");
});

it("offers removal for a history-only project and submits to its Node", async () => {
  const { models, location, actions } = setup();
  models.get(remote)!.projects = [];
  models.get(remote)!.history = [create(PastSessionSchema, { cwd: path })];
  const item = actions.projectMenu({ id: scopedId(remote, path), path });
  expect(item.props.children).toContain("Remove from sidebar");
  item.props.onClick();
  await Promise.resolve();
  expect(models.get(remote)!.commands.removeProject).toHaveBeenCalledWith(path);
  expect(models.get(entry)!.commands.removeProject).not.toHaveBeenCalled();
  expect(models.get(remote)!.projects).toEqual([]);
  expect(location.hash).toBe("#/");
});
