import { formatRelay, hashLink, newId, parseLink, scheme } from "@vandra/app";
import { useMemo, useSyncExternalStore } from "react";
import { type SettingsSubpage, settingsSubpages } from "./settingsPages.ts";

// Route is what the main area shows. It lives in the address's fragment,
// as a link's https twin does, so that any server can serve the app.
// own is the Node's agents' own configurations.
export type ProviderSelection =
  { id: string } | { preset: string } | { own: true } | { console: true };

// SharingView is a part of the sharing page; a person's key, hex or
// "share:…", is never one of their names.
export const sharingViews = ["with-me", "by-me", "reviews", "activity"] as const;
export type SharingView = (typeof sharingViews)[number];

type PageRoute =
  | { kind: "home" }
  | { kind: "shared"; id: string }
  // subagent: the call of one of its agent's subagents, opened to read.
  | { kind: "conversation"; id: string; subagent?: string; find?: string; findItem?: string }
  | { kind: "project"; path: string }
  // all: every Node's together; quota: the Network's plans and who uses
  // each.
  | { kind: "usage"; all?: true; quota?: true }
  | { kind: "sharing"; person?: string; view?: SharingView }
  | { kind: "providers"; selection?: ProviderSelection }
  | {
      kind: "devices";
      page?: "temporary" | "pair" | "https" | "lan";
    }
  // The Network's relays; add, a relay a relay link offers.
  | { kind: "relays"; add?: string }
  // open: a vandra:// link to follow, of any other kind.
  | { kind: "open"; link: string }
  // add: how to add another machine to the Network; all: every machine's
  // versions together.
  | { kind: "nodes"; add?: true; all?: true }
  | { kind: "settings"; page?: SettingsSubpage }
  | { kind: "search"; text: string }
  | { kind: "new"; project?: string | null };

export type Route = PageRoute & { node?: string };

export function resolveNode(
  prefix: string | undefined,
  keys: string[],
  entry: string,
): string | undefined {
  if (prefix === undefined) return entry;
  const matches = keys.filter((key) => key.startsWith(prefix));
  return matches.length === 1 ? matches[0] : undefined;
}

// nodeRoutes are the pages of one Node, which may be another than the entry.
const nodeRoutes = ["conversation", "project", "new", "nodes", "providers", "devices", "usage"];

export function parseRoute(hash: string): Route {
  try {
    const match = /^#\/n\/([0-9a-f]{12})\/(.*)$/s.exec(hash);
    if (match) {
      const route = parsePageRoute(`#/${match[2]}`);
      return nodeRoutes.includes(route.kind) ? { ...route, node: match[1]! } : { kind: "home" };
    }
    return parsePageRoute(hash);
  } catch {
    return { kind: "home" };
  }
}

// pageWords begin the app's own routes; any other first word in the
// address begins a link's twin, "#/<path>?<fragment>".
const pageWords = new Set([
  "shared",
  "c",
  "p",
  "new",
  "sharing",
  "usage",
  "devices",
  "relays",
  "nodes",
  "settings",
  "providers",
  "search",
  "n",
  "open",
  "join",
]);

// linkOfHash is the vandra:// link the address holds, unread: a twin's, or
// one in "#/open/<link>", as the apps hand on a link they were opened with,
// or a twin they scanned or were given.
export function linkOfHash(hash: string): string | undefined {
  const open = /^#\/open\/(.+)$/s.exec(hash)?.[1];
  if (open !== undefined) {
    let link: string;
    try {
      link = decodeURIComponent(open);
    } catch {
      return undefined;
    }
    if (link.slice(0, scheme.length).toLowerCase() === scheme) return link;
    const twin = /^https?:\/\/[^/?#]+\/?(#\/.*)$/is.exec(link)?.[1];
    return twin === undefined ? undefined : linkOfHash(twin);
  }
  const word = /^#\/([A-Za-z]+)(?:[/?]|$)/.exec(hash)?.[1]?.toLowerCase();
  if (!word) return undefined;
  if (word === "relays" ? !/^#\/relays\/./i.test(hash) : pageWords.has(word)) return undefined;
  return hashLink(hash);
}

// A find URL can be copied or kept in history. Its text stays in this
// page, with the last few searches available to Back and Forward.
const searches = new Map<string, string>();
function searchKey(text: string) {
  for (const [key, value] of searches) if (value === text) return key;
  const key = newId();
  if (searches.size === 16) searches.delete(searches.keys().next().value!);
  if (new TextEncoder().encode(text).length <= 256) searches.set(key, text);
  return key;
}

function parsePageRoute(hash: string): PageRoute {
  const link = linkOfHash(hash);
  if (link !== undefined) {
    try {
      const read = parseLink(link);
      if (read.kind === "relay") return { kind: "relays", add: read.relay };
    } catch {
      // What the link is is for the page that opens it to say.
    }
    return { kind: "open", link };
  }
  const [kind = "", rest = ""] = hash.replace(/^#\/?/, "").split(/\/(.*)/s);
  const arg = decodeURIComponent(rest);
  switch (kind) {
    case "shared":
      return /^[0-9a-f]{32}$/.test(arg) ? { kind: "shared", id: arg } : { kind: "home" };
    case "c": {
      const find = /^([^/]+)\/find\/([^/]+)(?:\/([^/]+))?$/s.exec(rest);
      if (find)
        return {
          kind: "conversation",
          id: decodeURIComponent(find[1]!),
          find: searches.get(find[2]!) ?? "",
          ...(find[3] && { findItem: decodeURIComponent(find[3]) }),
        };
      // Each part is encoded, so "/a/" only ever separates them.
      const [id = "", call] = rest.split(/\/a\/(.*)/s).map(decodeURIComponent);
      if (!id || call === "") return { kind: "home" };
      return call === undefined
        ? { kind: "conversation", id }
        : { kind: "conversation", id, subagent: call };
    }
    case "p":
      return arg ? { kind: "project", path: arg } : { kind: "home" };
    case "new":
      return arg ? { kind: "new", project: arg === "none" ? null : arg } : { kind: "new" };
    case "sharing":
      if (!arg) return { kind: "sharing" };
      return (sharingViews as readonly string[]).includes(arg)
        ? { kind: "sharing", view: arg as SharingView }
        : { kind: "sharing", person: arg };
    case "usage":
      return arg === "all"
        ? { kind: "usage", all: true }
        : arg === "quota"
          ? { kind: "usage", quota: true }
          : { kind: "usage" };
    case "devices":
      return arg === ""
        ? { kind: "devices" }
        : arg === "temporary" || arg === "pair" || arg === "https" || arg === "lan"
          ? { kind: "devices", page: arg }
          : { kind: "home" };
    case "relays":
      return { kind: "relays" };
    case "nodes":
      return arg === "add"
        ? { kind: "nodes", add: true }
        : arg === "all"
          ? { kind: "nodes", all: true }
          : { kind: "nodes" };
    case "settings": {
      const page = settingsSubpages.find((p) => p === arg);
      return page ? { kind: "settings", page } : { kind: "settings" };
    }
    case "providers": {
      if (!rest) return { kind: "providers" };
      if (rest === "console") return { kind: "providers", selection: { console: true } };
      if (rest === "own") return { kind: "providers", selection: { own: true } };
      if (rest.startsWith("new/")) {
        const preset = decodeURIComponent(rest.slice(4));
        return preset && !preset.includes("/")
          ? { kind: "providers", selection: { preset } }
          : { kind: "home" };
      }
      return { kind: "providers", selection: { id: arg } };
    }
    case "search":
      return { kind: "search", text: arg };
  }
  return { kind: "home" };
}

export function routeHref(r: Route, entry?: string): string {
  const href = pageHref(r);
  return r.node && r.node.slice(0, 12) !== entry?.slice(0, 12) && nodeRoutes.includes(r.kind)
    ? `#/n/${r.node.slice(0, 12)}/${href.slice(2)}`
    : href;
}

function pageHref(r: PageRoute): string {
  switch (r.kind) {
    case "home":
      return "#/";
    case "shared":
      return `#/shared/${r.id}`;
    case "conversation":
      if (r.find !== undefined)
        return `#/c/${encodeURIComponent(r.id)}/find/${searchKey(r.find)}${r.findItem ? `/${encodeURIComponent(r.findItem)}` : ""}`;
      return `#/c/${encodeURIComponent(r.id)}${r.subagent === undefined ? "" : `/a/${encodeURIComponent(r.subagent)}`}`;
    case "project":
      return `#/p/${encodeURIComponent(r.path)}`;
    case "new":
      return r.project === undefined
        ? "#/new"
        : `#/new/${r.project === null ? "none" : encodeURIComponent(r.project)}`;
    case "sharing":
      return r.person
        ? `#/sharing/${encodeURIComponent(r.person)}`
        : r.view
          ? `#/sharing/${r.view}`
          : "#/sharing";
    case "usage":
      return r.all ? "#/usage/all" : r.quota ? "#/usage/quota" : "#/usage";
    case "devices":
      return r.page ? `#/devices/${r.page}` : "#/devices";
    case "relays":
      return r.add ? `#/${formatRelay(r.add).slice(scheme.length)}` : "#/relays";
    case "open":
      return `#/open/${encodeURIComponent(r.link)}`;
    case "nodes":
      return r.add ? "#/nodes/add" : r.all ? "#/nodes/all" : "#/nodes";
    case "settings":
      return r.page ? `#/settings/${r.page}` : "#/settings";
    case "providers":
      return !r.selection
        ? "#/providers"
        : "id" in r.selection
          ? `#/providers/${encodeURIComponent(r.selection.id)}`
          : "console" in r.selection
            ? "#/providers/console"
            : "own" in r.selection
              ? "#/providers/own"
              : `#/providers/new/${encodeURIComponent(r.selection.preset)}`;
    case "search":
      return r.text === "" ? "#/search" : `#/search/${encodeURIComponent(r.text)}`;
  }
}

export function navigate(r: Route, replace = false) {
  if (replace) {
    window.history.replaceState(null, "", routeHref(r));
    window.dispatchEvent(new HashChangeEvent("hashchange"));
  } else {
    location.hash = routeHref(r);
  }
}

function subscribe(onChange: () => void) {
  window.addEventListener("hashchange", onChange);
  return () => window.removeEventListener("hashchange", onChange);
}

export function useRoute(): Route {
  const hash = useSyncExternalStore(
    subscribe,
    () => location.hash,
    () => "",
  );
  return useMemo(() => parseRoute(hash), [hash]);
}
