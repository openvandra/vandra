import type { Mirror } from "@openvandra/keywire/state";
import { AGENTS, HISTORY, PROJECTS, PROVIDERS, REQUESTS, SESSIONS } from "@vandra/app";

// The machine view uses projects, sessions and history; its composer needs
// both catalogs, and conversation status depends on pending requests.
const viewCollections = [PROJECTS, SESSIONS, HISTORY, REQUESTS, AGENTS, PROVIDERS];

export function nodeSync(mirrors: readonly Pick<Mirror, "collection" | "synced">[]) {
  const synced = (collection: string) =>
    mirrors.some((m) => m.collection === collection && m.synced);
  return {
    synced: viewCollections.every(synced),
    composerSynced: synced(AGENTS) && synced(PROVIDERS) && synced(SESSIONS),
  };
}
