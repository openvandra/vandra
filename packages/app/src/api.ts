import {
  create,
  type DescMethod,
  type DescMethodUnary,
  fromBinary,
  getOption,
  type MessageInitShape,
  type MessageShape,
  toBinary,
} from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { commandResult } from "./command.ts";
import { type Method, MethodKind, method } from "./gen/vandra/app/v1/api_options_pb.ts";
import { Vandra } from "./gen/vandra/app/v1/api_pb.ts";

// API is the Node's API, as api.proto declares it: every method with its
// request and response types; declared() says how it is called and by whom.
export const API = Vandra.method;

// declared is m's declaration: its name, kind, callers and description.
export function declared(m: DescMethod): Method {
  return getOption(m, method);
}

function named(m: DescMethodUnary, kind: MethodKind): string {
  const d = declared(m);
  if (d.kind !== kind) throw new Error(`${d.name} is not a ${MethodKind[kind]}`);
  return d.name;
}

// query asks the query m of client with a request made from init, and
// answers its response.
export async function query<M extends DescMethodUnary>(
  client: Pick<Remote, "query">,
  m: M,
  init?: MessageInitShape<M["input"]>,
  signal?: AbortSignal,
): Promise<MessageShape<M["output"]>> {
  const name = named(m, MethodKind.QUERY);
  const out: M["output"] = m.output;
  const args = toBinary(m.input, create(m.input, init));
  const reply = signal ? client.query(name, args, { signal }) : client.query(name, args);
  return fromBinary(out, await reply);
}

// command submits the command m to client with a request made from init,
// and answers the result the Node recorded; it throws the Node's Failure.
export async function command<M extends DescMethodUnary>(
  client: Pick<Remote, "command">,
  m: M,
  init?: MessageInitShape<M["input"]>,
): Promise<MessageShape<M["output"]>> {
  const name = named(m, MethodKind.COMMAND);
  const out: M["output"] = m.output;
  return fromBinary(
    out,
    await commandResult(client, name, toBinary(m.input, create(m.input, init))),
  );
}
