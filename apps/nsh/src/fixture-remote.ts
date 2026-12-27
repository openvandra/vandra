import { type CommandOutcome, Failure } from "@openvandra/keywire/state";
import { API, declared, MethodKind } from "@vandra/app";

type Answer = (name: string, data: Uint8Array) => Promise<Uint8Array>;

const kinds = new Map(
  Object.values(API).map((m) => {
    const { name, kind } = declared(m);
    return [name, kind] as const;
  }),
);

// answering is how a fake Node takes queries and commands: only those the
// Node's API declares, each asked as what it is declared, as a real one does.
export function answering(answer: Answer) {
  const asked = (kind: MethodKind, name: string, data: Uint8Array = new Uint8Array()) => {
    if (kinds.get(name) !== kind)
      throw new Failure(
        kind === MethodKind.QUERY ? "not_found" : "unknown_command",
        `no ${kind === MethodKind.QUERY ? "query" : "command"} named ${name}`,
      );
    return answer(name, data);
  };
  return {
    query: async (name: string, data?: Uint8Array) => asked(MethodKind.QUERY, name, data),
    command: async (name: string, data?: Uint8Array): Promise<CommandOutcome> => {
      try {
        return { accepted: true, result: await asked(MethodKind.COMMAND, name, data) };
      } catch (cause) {
        if (cause instanceof Failure)
          return { accepted: false, code: cause.code, message: cause.message };
        throw cause;
      }
    },
  };
}
