import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { API, declared } from "./api.ts";
import { commandResult } from "./command.ts";
import {
  CheckUpdateSchema,
  InstallUpdateSchema,
  SetUpdateSchema,
  type Update,
  UpdateAllResultSchema,
  UpdateAllSchema,
  UpdateSchema,
} from "./gen/vandra/app/v1/update_pb.ts";

export * from "./gen/vandra/app/v1/update_pb.ts";

export const UPDATE = "update";

export const decodeUpdate = (data: Uint8Array): Update => fromBinary(UpdateSchema, data);

// checkUpdate has the Node look for a release now; the collection tells
// how the check ends.
export async function checkUpdate(client: Pick<Remote, "command">): Promise<Update> {
  const args = toBinary(CheckUpdateSchema, create(CheckUpdateSchema));
  return decodeUpdate(await commandResult(client, declared(API.nodeCheckUpdate).name, args));
}

// installUpdate has the Node install the available release, which it
// refuses as "running" while agent turns run there, and as "installing"
// while agents are installed there, unless forced. A release that failed to
// start there before requires confirmation of its digest.
export async function installUpdate(
  client: Pick<Remote, "command">,
  force: boolean,
  retrySha256 = "",
): Promise<Update> {
  const args = toBinary(
    InstallUpdateSchema,
    create(InstallUpdateSchema, { force, retryRefused: !!retrySha256, retrySha256 }),
  );
  return decodeUpdate(await commandResult(client, declared(API.nodeInstallUpdate).name, args));
}

// setUpdateAutoCheck turns the Node's own checks for releases on or off.
export async function setUpdateAutoCheck(
  client: Pick<Remote, "command">,
  autoCheck: boolean,
): Promise<Update> {
  const args = toBinary(SetUpdateSchema, create(SetUpdateSchema, { autoCheck }));
  return decodeUpdate(await commandResult(client, declared(API.nodeSetUpdate).name, args));
}

// Submit one wave of machines after their agent updates finish.
export async function updateAllNodes(
  client: Pick<Remote, "command">,
  operationId: string,
  nodes: string[],
  force: boolean,
) {
  if (!nodes.length) throw new Error("An update wave requires at least one Node");
  const args = toBinary(UpdateAllSchema, create(UpdateAllSchema, { operationId, nodes, force }));
  return fromBinary(
    UpdateAllResultSchema,
    await commandResult(client, declared(API.nodeUpdateAll).name, args),
  ).results;
}
