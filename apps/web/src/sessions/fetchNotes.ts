import type { Remote } from "@openvandra/keywire/state";
import { API, query } from "@vandra/app";

export type NotesClient = Pick<Remote, "query">;

export const releaseVersion = /^v?\d+\.\d+\.\d+$/;
const key = "vandra.releaseNotes";
const pending = new Map<string, Promise<string>>();

function cached(): [string, string][] {
  try {
    const entries = JSON.parse(localStorage.getItem(key) ?? "[]");
    return entries.filter((e: unknown) => Array.isArray(e) && typeof e[1] === "string");
  } catch {
    return [];
  }
}

async function load(tag: string, client: NotesClient): Promise<string> {
  const { body } = await query(client, API.nodeReleaseNotes, { tag });
  if (!body || body.length > 65536) return "";
  try {
    localStorage.setItem(key, JSON.stringify([[tag, body], ...cached().slice(0, 7)]));
  } catch {
    // Storage may be disabled; the open dialog can still show the notes.
  }
  return body;
}

export function releaseNotes(version: string, client?: NotesClient): Promise<string> {
  if (!releaseVersion.test(version)) return Promise.resolve("");
  const tag = version.startsWith("v") ? version : `v${version}`;
  const hit = cached().find(([name]) => name === tag);
  if (hit) return Promise.resolve(hit[1]);
  if (!client) return Promise.resolve("");
  const active = pending.get(tag);
  if (active) return active;
  const request = load(tag, client).finally(() => pending.delete(tag));
  pending.set(tag, request);
  return request;
}

export function changelog(body: string): string {
  const assets =
    /^\| \| \|\r?\n\|---\|---\|(?:\r?\n\| [^|\r\n]+ \| `[Vv]andra[^`|\r\n]+` \|)+\r?\n?$/;
  return body
    .split(/\r?\n\r?\n/)
    .filter((section) => !assets.test(section))
    .join("\n\n");
}
