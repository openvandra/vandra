import { fromBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import {
  decodeRequest,
  decodeSession,
  PROJECTS,
  type Project,
  ProjectSchema,
  REQUESTS,
  type Request,
  SESSIONS,
  type Session,
} from "@vandra/app";
import { type DecodedRows, type Decoder, Decoding } from "./decoding.ts";

export type SidebarNode = {
  key: string;
  resource: string;
  name: string;
  sessions: Session[];
  sessionsReady?: boolean;
  projects: Project[];
  requests: Request[];
};

type Held = { value: SidebarNode; rows: { close(): void }[] };

// One authoritative catalog per roster owner, retained while it is offline.
export class SidebarCatalog {
  #nodes = new Map<string, Held>();
  // Last known rows per peer key across reconnects and machine switches; cleared on reset().
  #kept = new Map<string, SidebarNode>();
  constructor(
    private publish: (nodes: SidebarNode[]) => void,
    private decoding: Decoder = new Decoding(),
  ) {}
  sync(owners: { key: string; resource: string; name: string }[], remote: (key: string) => Remote) {
    const keys = new Set(owners.map((owner) => owner.key));
    for (const [key, node] of this.#nodes) {
      if (keys.has(key)) continue;
      for (const rows of node.rows) rows.close();
      this.#nodes.delete(key);
    }
    for (const key of this.#kept.keys()) if (!keys.has(key)) this.#kept.delete(key);
    for (const owner of owners) {
      const previous = this.#nodes.get(owner.key);
      if (previous) {
        previous.value = { ...previous.value, ...owner };
        this.#kept.set(owner.key, previous.value);
        continue;
      }
      const kept = this.#kept.get(owner.key);
      const node: Held = {
        value: kept
          ? { ...kept, ...owner }
          : { ...owner, sessions: [], projects: [], requests: [] },
        rows: [],
      };
      this.#nodes.set(owner.key, node);
      this.#kept.set(owner.key, node.value);
      const client = remote(owner.key);
      const change = (value: Partial<SidebarNode>) => {
        node.value = { ...node.value, ...value };
        this.#kept.set(owner.key, node.value);
        this.#emit();
      };
      const apply = <T>(had: boolean, set: (list: T[], synced: boolean) => void) => {
        // Hold a retained list until the mirror finishes syncing; stream into an empty one.
        let held = had;
        return (rows: DecodedRows<T>) => {
          if (rows.synced) {
            held = rows.entries.size > 0;
            set(rows.list, true);
          } else if (!held && rows.entries.size) {
            set(rows.list, false);
          }
        };
      };
      node.rows.push(
        this.decoding.follow(
          client,
          SESSIONS,
          decodeSession,
          apply(Boolean(kept?.sessions.length), (sessions, sessionsReady) =>
            change({ sessions, sessionsReady }),
          ),
        ),
        this.decoding.follow(
          client,
          PROJECTS,
          (data) => fromBinary(ProjectSchema, data),
          apply(Boolean(kept?.projects.length), (projects) => change({ projects })),
        ),
        this.decoding.follow(
          client,
          REQUESTS,
          decodeRequest,
          apply(Boolean(kept?.requests.length), (requests) => change({ requests })),
        ),
      );
    }
    this.#emit();
  }
  #emit() {
    this.publish([...this.#nodes.values()].map(({ value }) => value));
  }
  close() {
    for (const node of this.#nodes.values()) for (const rows of node.rows) rows.close();
    // Leave the last published rows on screen across reconnects; reset() clears them.
    this.#nodes.clear();
  }
  reset() {
    this.close();
    this.#kept.clear();
  }
}
