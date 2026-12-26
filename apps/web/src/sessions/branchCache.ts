import type { Remote } from "@openvandra/keywire/state";
import { readBranch } from "@vandra/app";

type Client = Pick<Remote, "query">;

// A Node runs only a few of a device's queries at a time. Branches are asked
// for every project a page lists, so they are asked one at a time: the
// other slots stay free for what a person is waiting on, such as folders.
type Ask = PromiseWithResolvers<string>;
type Line = { busy: boolean; waiting: Map<string, Ask> };

const lines = new WeakMap<Client, Line>();
const known = new WeakMap<Client, Map<string, string>>();

// maxWaiting bounds the paths waiting to be asked of each Node.
export const maxWaiting = 512;
// knownPaths bounds the answers kept for each Node, the least recently
// answered forgotten first.
export const knownPaths = 512;

// knownBranch is what client last said of path's branch: empty for none or
// a detached HEAD, undefined if not yet known.
export function knownBranch(client: Client, path: string): string | undefined {
  return known.get(client)?.get(path);
}

// askBranch asks client for path's branch behind any other branch asks,
// sharing one ask for a path already waiting.
export function askBranch(client: Client, path: string): Promise<string> {
  let line = lines.get(client);
  if (!line) {
    line = { busy: false, waiting: new Map() };
    lines.set(client, line);
  }
  const waiting = line.waiting.get(path);
  if (waiting) return waiting.promise;
  if (line.waiting.size >= maxWaiting)
    return Promise.reject(new Error("too many branch asks waiting"));
  const ask = Promise.withResolvers<string>();
  line.waiting.set(path, ask);
  void drain(client, line);
  return ask.promise;
}

async function drain(client: Client, line: Line) {
  if (line.busy) return;
  line.busy = true;
  try {
    for (
      let next = line.waiting.entries().next();
      !next.done;
      next = line.waiting.entries().next()
    ) {
      const [path, ask] = next.value;
      // An ask arriving while this one runs waits for an answer of its own.
      line.waiting.delete(path);
      try {
        const name = await readBranch(client, path);
        remember(client, path, name);
        ask.resolve(name);
      } catch (e) {
        ask.reject(e);
      }
    }
  } finally {
    line.busy = false;
  }
}

function remember(client: Client, path: string, name: string) {
  const paths = known.get(client) ?? new Map<string, string>();
  known.set(client, paths);
  paths.delete(path);
  paths.set(path, name);
  if (paths.size > knownPaths) paths.delete(paths.keys().next().value!);
}
