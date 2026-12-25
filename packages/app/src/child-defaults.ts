import { create, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import {
  type ChildDefaults,
  ChildDefaultsSchema,
  SaveChildDefaultsSchema,
  SetProjectChildDefaultsSchema,
} from "./gen/vandra/app/v1/child_defaults_pb.ts";

export type {
  AgentDefault,
  ChildDefaults,
  DefaultModel,
} from "./gen/vandra/app/v1/child_defaults_pb.ts";
export { ChildDefaultsSchema } from "./gen/vandra/app/v1/child_defaults_pb.ts";

// CHILD_DEFAULTS holds, under CHILD_DEFAULTS_ID, what sessions agents
// start run where the call leaves it out, as the Network's Nodes share it.
export const CHILD_DEFAULTS = "child-defaults";
export const CHILD_DEFAULTS_ID = "network";
// PROJECT_CHILD_DEFAULTS holds a project's override, by its path, on the
// project's Node.
export const PROJECT_CHILD_DEFAULTS = "project-child-defaults";

export type ChildDefaultsInit = MessageInitShape<typeof ChildDefaultsSchema>;

export const decodeChildDefaults = (data: Uint8Array): ChildDefaults =>
  fromBinary(ChildDefaultsSchema, data);

// saveChildDefaults sets the Network's setting, for every Node of it.
export function saveChildDefaults(
  client: Pick<Remote, "command">,
  defaults: ChildDefaultsInit,
): Promise<CommandOutcome> {
  return client.command(
    "childDefaults.save",
    toBinary(SaveChildDefaultsSchema, create(SaveChildDefaultsSchema, { defaults })),
  );
}

// setProjectChildDefaults sets the override of the project at path on
// client's Node; one setting nothing removes it.
export function setProjectChildDefaults(
  client: Pick<Remote, "command">,
  path: string,
  defaults: ChildDefaultsInit,
): Promise<CommandOutcome> {
  return client.command(
    "project.setChildDefaults",
    toBinary(
      SetProjectChildDefaultsSchema,
      create(SetProjectChildDefaultsSchema, { path, defaults }),
    ),
  );
}
