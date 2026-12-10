import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { commandResult } from "./command.ts";
import {
  CheckUpdateSchema,
  InstallUpdateSchema,
  SetUpdateSchema,
  type Update,
  UpdateSchema,
} from "./gen/vandra/app/v1/update_pb.ts";

export * from "./gen/vandra/app/v1/update_pb.ts";

export const UPDATE = "update";

export const decodeUpdate = (data: Uint8Array): Update => fromBinary(UpdateSchema, data);

// checkUpdate has the Node look for a release now; the collection tells
// how the check ends.
export async function checkUpdate(client: Pick<Remote, "command">): Promise<Update> {
  const args = toBinary(CheckUpdateSchema, create(CheckUpdateSchema));
  return decodeUpdate(await commandResult(client, "node.checkUpdate", args));
}

// installUpdate has the Node install the available release, which it
// refuses as "running" while agent turns run there, and as "installing"
// while agents are installed there, unless forced.
export async function installUpdate(
  client: Pick<Remote, "command">,
  force: boolean,
): Promise<Update> {
  const args = toBinary(InstallUpdateSchema, create(InstallUpdateSchema, { force }));
  return decodeUpdate(await commandResult(client, "node.installUpdate", args));
}

// setUpdateAutoCheck turns the Node's own checks for releases on or off.
export async function setUpdateAutoCheck(
  client: Pick<Remote, "command">,
  autoCheck: boolean,
): Promise<Update> {
  const args = toBinary(SetUpdateSchema, create(SetUpdateSchema, { autoCheck }));
  return decodeUpdate(await commandResult(client, "node.setUpdate", args));
}
